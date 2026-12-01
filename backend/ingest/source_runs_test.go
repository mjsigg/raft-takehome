package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/db"
)

func TestSourceRunLifecycleAndHops(t *testing.T) {
	databaseURL := os.Getenv("RAFT_SOURCE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set RAFT_SOURCE_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, databaseURL, config.DatabaseConfig{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	// A unique host keeps this test to its own rows.
	base := fmt.Sprintf("https://runs-%d.example.com/", time.Now().UnixNano())
	parse := func(raw string) *url.URL {
		u, err := ParsePublicSourceURL(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	begin := func(raw string, opts SourceOptions) string {
		id, err := beginSourceCheck(ctx, pool, parse(raw), raw, opts, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish := func(runID, submitted, canonical string, outcome SourceOutcome, parentID string, depth int, candidates []SourceCandidate) SourceDocument {
		now := time.Now().UTC()
		saved, err := recordSourceCheck(ctx, pool, submitted, SourceDocument{
			CanonicalURL: canonical, OriginalURL: submitted, Publisher: "runs.example.com",
			FirstSeenAt: now, LastCheckedAt: now, Outcome: outcome, Candidates: candidates,
			ParentID: parentID, Depth: depth, runRowID: runID,
			Issues: []SourceIssue{{Level: IssueField, Stage: StageNormalize, Code: IssueFieldUnstated, Detail: "kept"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	runState := func(id string) (outcome SourceOutcome, state RunState) {
		if err := pool.QueryRow(ctx, "SELECT outcome, run_state FROM source_documents WHERE id = $1::uuid", id).Scan(&outcome, &state); err != nil {
			t.Fatal(err)
		}
		return
	}

	candidates := []SourceCandidate{{State: CandidateError, DetailURL: base + "ungrounded"}}
	for _, name := range []string{"a", "b", "b", "c", "d", "e"} {
		c := SourceCandidate{State: CandidateIncomplete, DetailURL: base + name}
		c.Listing.ObservedMerchant = "Merchant " + name
		candidates = append(candidates, c)
	}
	parentRun := begin(base+"roundup", SourceOptions{Limits: testLimits})
	if outcome, state := runState(parentRun); outcome != SourcePending || state != RunRunning {
		t.Fatalf("started run = %s/%s, want pending/running", outcome, state)
	}
	parent := finish(parentRun, base+"roundup", base+"roundup", SourceCandidates, "", 0, candidates)
	if parent.ID != parentRun || parent.RunState != RunIdle {
		t.Fatalf("finished run did not settle its own row: %+v", parent)
	}

	child := begin(base+"a", SourceOptions{ParentID: parent.ID, Depth: 1, FocusMerchant: "Merchant a"})
	saved := finish(child, base+"a", base+"a", SourceFetchFailed, parent.ID, 1, []SourceCandidate{})
	if saved.ParentID != parent.ID || saved.Depth != 1 {
		t.Fatalf("child lost its parent: %+v", saved)
	}
	stuck := begin(base+"b", SourceOptions{ParentID: parent.ID, Depth: 1})

	hopNames := func() string {
		hops, err := nextSourceHops(ctx, pool, parent, testLimits.ChildLinksPerRun)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, h := range hops {
			names = append(names, strings.TrimPrefix(h.target.String(), base))
		}
		return strings.Join(names, ",")
	}
	if got := hopNames(); got != "c,d,e" {
		t.Fatalf("hops while b is running = %q", got)
	}
	// A restarted server releases runs its predecessor left behind, without touching finished ones.
	if n, err := InterruptStaleRuns(ctx, pool); err != nil || n < 1 {
		t.Fatalf("interrupted %d runs, %v", n, err)
	}
	if outcome, state := runState(stuck); outcome != SourcePending || state != RunInterrupted {
		t.Fatalf("stale run = %s/%s, want pending/interrupted", outcome, state)
	}
	if _, state := runState(parent.ID); state != RunIdle {
		t.Fatalf("finished parent became %s", state)
	}
	if got := hopNames(); got != "b,c,d" {
		t.Fatalf("hops after interruption = %q", got)
	}
	stats, err := sourceLinkStats(ctx, pool, parent)
	if err != nil || stats != (LinkStats{Total: 5, Followed: 1, Failed: 1}) {
		t.Fatalf("link stats = %+v, %v", stats, err)
	}

	// Re-checking a known page keeps its evidence while running and if interrupted.
	if again := begin(base+"roundup", SourceOptions{Limits: testLimits}); again != parent.ID {
		t.Fatal("re-check created a second row")
	}
	if err := markSourceInterrupted(ctx, pool, parent.ID); err != nil {
		t.Fatal(err)
	}
	if outcome, state := runState(parent.ID); outcome != SourceCandidates || state != RunInterrupted {
		t.Fatalf("interrupted re-check = %s/%s", outcome, state)
	}

	// A redirect onto an already known document leaves no orphaned pending row.
	alias := begin(base+"alias", SourceOptions{Limits: testLimits})
	if merged := finish(alias, base+"alias", base+"roundup", SourceCandidates, "", 0, candidates); merged.ID != parent.ID {
		t.Fatal("redirect did not merge into the known document")
	}
	docs, err := ListSourceDocuments(ctx, pool, testLimits.RecentDocuments)
	if err != nil {
		t.Fatal(err)
	}
	mine := 0
	for _, d := range docs {
		if strings.HasPrefix(d.CanonicalURL, base) {
			mine++
			if d.Outcome != SourcePending && (len(d.Issues) != 1 || d.Issues[0].Detail != "kept") {
				t.Fatalf("issues were not stored: %+v", d.Issues)
			}
		}
	}
	if mine != 3 {
		t.Fatalf("listed %d documents, want the parent and two children", mine)
	}
}

func TestEventScopedHops(t *testing.T) {
	parent := SourceDocument{
		CanonicalURL: "https://vetsfirst.org/2022-veterans-day-discounts-and-freebies/",
		Blocks: []Block{
			{
				ID:   "b5",
				Kind: BlockParagraph,
				Text: "https://news.va.gov/109711/veterans-day-discounts-free-meals/",
				Links: []Link{
					{Text: "https://news.va.gov/109711/veterans-day-discounts-free-meals/", Href: "https://news.va.gov/109711/veterans-day-discounts-free-meals/"},
				},
			},
			{
				ID:   "b6",
				Kind: BlockOther,
				Text: "Monica Quinn",
				Links: []Link{
					{Text: "Monica Quinn", Href: "https://vetsfirst.org/author/monica-quinn/"},
					{Text: "Updates", Href: "https://vetsfirst.org/category/updates/"},
				},
			},
			{
				ID:   "b8",
				Kind: BlockOther,
				Text: "FacebookTwitter",
				Links: []Link{
					{Text: "Facebook", Href: "https://www.facebook.com/sharer.php?u=%2F2022-veterans-day-discounts-and-freebies%2F"},
					{Text: "Twitter", Href: "https://twitter.com/share?url=%2F2022-veterans-day-discounts-and-freebies%2F"},
				},
			},
		},
	}

	hops := parentHops(parent)
	if len(hops) != 1 {
		t.Fatalf("parentHops returned %d hops (%+v), want 1", len(hops), hops)
	}
	if hops[0].target.String() != "https://news.va.gov/109711/veterans-day-discounts-free-meals/" {
		t.Fatalf("hop target = %q", hops[0].target.String())
	}
	if hops[0].merchant != "" {
		t.Fatalf("event-scoped hop merchant = %q, want empty", hops[0].merchant)
	}
}

func TestYearInferenceCompletesCandidate(t *testing.T) {
	const excerpt = "Example Books gives veterans 15% off on November 11 with military ID at all stores."
	response := `{"candidates":[{"observed_merchant":"Example Books","offer_summary":"15% off","scope":"local","category":"retail","stated_dates":"November 11","year":null,"valid_from":null,"valid_through":null,"eligibility":["veterans"],"requires_id":true,"id_proof":"military ID","location_scope":"all stores","supporting_excerpt":"` + excerpt + `"}]}`
	target, err := ParsePublicSourceURL("https://publisher.example/2026-offers")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: sourceFixtureTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Request: req,
			Body: io.NopCloser(strings.NewReader("<main><p>" + excerpt + "</p></main>"))}, nil
	})}
	var prompt string
	extractor := sourceFixtureExtractor(func(_ context.Context, rules, text string, _ json.RawMessage) (json.RawMessage, error) {
		prompt = rules
		return citing(json.RawMessage(response), text), nil
	})
	doc := checkPublicSource(context.Background(), client, target, nil, extractor, 96<<10,
		SourceOptions{Limits: testLimits, Depth: 1, FocusMerchant: "Example Books"}, func(ev StageEvent) {
			if ev.Stage != "normalize" && ev.Document != nil && ev.Document.Outcome != SourcePending {
				t.Errorf("stage %s reported outcome %q before finishing", ev.Stage, ev.Document.Outcome)
			}
		})
	if doc.Outcome != SourceCandidates || len(doc.Candidates) != 1 || doc.Candidates[0].State != CandidateComplete {
		t.Fatalf("year inference left the candidate unfinished: %+v", doc)
	}
	if prompt != doc.NormalizePrompt || !strings.Contains(prompt, `"Example Books"`) {
		t.Fatalf("displayed prompt differs from the one sent: %q", prompt)
	}
}
