package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/db"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestResolveRunPostgres(t *testing.T) {
	databaseURL := os.Getenv("RAFT_SOURCE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set RAFT_SOURCE_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, databaseURL, config.DatabaseConfig{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	doc, c, _ := resolveCase(t)
	c.DetailURL = "" // no network
	clean := c
	clean.Error, clean.State = "", CandidateComplete
	var id string
	if err := pool.QueryRow(ctx, `
		INSERT INTO source_documents (canonical_url, original_url, submitted_urls, publisher, first_seen_at, last_checked_at, extraction_method,
			outcome, run_state, content_hash, cleaned_text, gate_provider, gate_kind, candidates, blocks)
		VALUES ($1, $1, ARRAY[$1::text], 'list.example', now(), now(), 'claude', 'candidates_produced', 'idle', 'h1', 'text', 'jev', 'roundup', $2, $3)
		RETURNING id::text`, fmt.Sprintf("https://resolve-%d.example.com/", time.Now().UnixNano()), []SourceCandidate{c, c, c, c, clean}, doc.Blocks).Scan(&id); err != nil {
		t.Fatal(err)
	}
	opts := SourceOptions{Limits: testLimits}
	begin := func(hash string, candidates ...int) (ResolveRun, error) {
		return BeginResolve(ctx, pool, ResolveInput{SourceDocumentID: id, ContentHash: hash, Candidates: candidates}, opts)
	}
	for _, tc := range []struct {
		name       string
		hash       string
		candidates []int
		want       error
	}{
		{"none", "h1", nil, deals.ErrInvalidInput}, {"over the cap", "h1", []int{0, 1, 2, 3}, deals.ErrInvalidInput},
		{"twice", "h1", []int{1, 1}, deals.ErrInvalidInput}, {"page changed", "h0", []int{0}, deals.ErrInvalidInput},
		{"no hash", "", []int{0}, deals.ErrInvalidInput}, {"nothing to resolve", "h1", []int{4}, deals.ErrInvalidInput},
		{"out of range", "h1", []int{9}, ErrCandidateNotFound},
	} {
		if _, err := begin(tc.hash, tc.candidates...); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}

	run, err := begin("h1", 0, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := begin("h1", 3); !errors.Is(err, deals.ErrInvalidInput) {
		t.Errorf("two runs on one page: %v", err)
	}
	// Meanwhile a person changes offer 2. Their change must win.
	if _, err := pool.Exec(ctx, `UPDATE source_documents SET candidates = jsonb_set(candidates, '{2,listing,offer_summary}', '"edited"') WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	calls := make(chan int, 3)
	for i := range 3 {
		calls <- i
	}
	model := sourceFixtureExtractor(func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		switch <-calls { // one call fails, one crashes, one succeeds: which offer gets which does not matter
		case 0:
			return nil, errors.New("down")
		case 1:
			panic("boom")
		}
		return resolveReply(t, "not_an_offer", nil, nil), nil
	})
	events := make(chan ResolveEvent, 10)
	if err := run.Resolve(ctx, pool, model, func(ev ResolveEvent) { events <- ev }); err != nil {
		t.Fatal(err)
	}
	close(events)
	count := map[StageState]int{}
	for ev := range events {
		count[ev.State]++
	}
	if count[StageRunning] != 3 || count[StageFail] != 2 || count[StageOK] != 1 {
		t.Errorf("events = %v", count)
	}

	// All three succeed; only the two unchanged offers are written.
	run, err = begin("h1", 0, 1)
	if err != nil {
		t.Fatalf("the page was not released: %v", err)
	}
	run.doc.Candidates[1].Listing.OfferSummary = "stale" // as if it changed during the run
	ok := sourceFixtureExtractor(func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return resolveReply(t, "fixed", []map[string]any{editItem("stated_dates", "November 11, 2026", "b3")}, nil), nil
	})
	if err := run.Resolve(ctx, pool, ok, func(ResolveEvent) {}); err != nil {
		t.Fatal(err)
	}
	var state RunState
	var saved []SourceCandidate
	if err := pool.QueryRow(ctx, `SELECT run_state, candidates FROM source_documents WHERE id = $1::uuid`, id).Scan(&state, &saved); err != nil {
		t.Fatal(err)
	}
	if state != RunIdle || saved[0].Resolution == nil || saved[0].Resolution.Verdict != "fixed" || saved[0].State != CandidateError {
		t.Errorf("%s %+v", state, saved[0])
	}
	if r := saved[1].Resolution; r != nil && r.Verdict == "fixed" {
		t.Error("a resolution was written onto an offer that changed")
	}
	if saved[2].Listing.OfferSummary != "edited" || saved[2].Resolution != nil {
		t.Errorf("the edit was lost: %+v", saved[2])
	}
	if !strings.Contains(saved[0].Resolution.Excerpt, "free tart") {
		t.Errorf("%+v", saved[0].Resolution)
	}
}
