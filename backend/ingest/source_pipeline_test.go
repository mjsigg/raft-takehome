package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
)

type gateFixture func() (ai.SourceGateResult, error)

func (g gateFixture) CheckSourceRelevance(context.Context, string, string) (ai.SourceGateResult, error) {
	return g()
}

// TestPipelineTrace pins the event order, and the document as of each event, for every way a
// check can end. Set UPDATE_PIPELINE_TRACE=1 to accept an intended change.
func TestPipelineTrace(t *testing.T) {
	const golden = "testdata/pipeline-trace.txt"
	const excerpt = "Example Books gives veterans 15% off on November 11 with military ID at all stores."
	offer := func(merchant, excerpt string) string {
		return fmt.Sprintf(`{"observed_merchant":%q,"offer_summary":"15%% off","scope":"local","category":"retail","stated_dates":"November 11","year":null,"valid_from":null,"valid_through":null,"eligibility":["veterans"],"requires_id":true,"id_proof":"military ID","location_scope":"all stores","supporting_excerpt":%q}`, merchant, excerpt)
	}
	reply := func(offers ...string) string { return `{"candidates":[` + strings.Join(offers, ",") + `]}` }
	const page = "<html><head><link rel=\"canonical\" href=\"https://publisher.example/offers/\"></head><main><h2>Deals</h2><p><a href=\"/books\">Example Books</a> gives veterans 15% off on November 11 with military ID at all stores.</p></main></html>"
	long := "<main><h2>One</h2><p>" + excerpt + strings.Repeat(" Filler text about the event.", 60) + "</p><h2>Two</h2><p>Bad Diner mentions something." + strings.Repeat(" More filler text here.", 80) + "</p></main>"

	relevant := gateFixture(func() (ai.SourceGateResult, error) {
		return ai.SourceGateResult{Relevant: true, Confidence: 0.9, Kind: "roundup", Provider: ai.ProviderJev}, nil
	})
	for _, tc := range []struct {
		name     string
		url      string
		status   int
		mime     string
		body     string
		fetchErr error
		gate     ai.SourceGate
		model    func(text string) (string, error)
		opts     SourceOptions
		cached   bool
		maxBytes int
	}{
		{name: "fetch error", fetchErr: errors.New("connection refused")},
		{name: "http 404", status: 404},
		{name: "not html", mime: "application/pdf"},
		{name: "empty page", body: "<main></main>"},
		{name: "over budget", body: page, maxBytes: 20},
		{name: "gate error", body: page, gate: gateFixture(func() (ai.SourceGateResult, error) { return ai.SourceGateResult{}, errors.New("gate down") })},
		{name: "gate blocks", body: page, gate: gateFixture(func() (ai.SourceGateResult, error) {
			return ai.SourceGateResult{Confidence: 0.1, Kind: "unrelated", Provider: ai.ProviderJev}, nil
		})},
		{name: "no extractor", body: page, gate: relevant},
		{name: "no gate", body: page, model: func(string) (string, error) { return reply(offer("Example Books", excerpt)), nil }},
		{name: "model error", body: page, gate: relevant, model: func(string) (string, error) { return "", errors.New("model down") }},
		{name: "invalid reply", body: page, gate: relevant, model: func(string) (string, error) { return `{}`, nil }},
		{name: "no offers", body: page, gate: relevant, model: func(string) (string, error) { return reply(), nil }},
		{name: "one offer", body: page, gate: relevant, model: func(string) (string, error) { return reply(offer("Example Books", excerpt)), nil }},
		{name: "only fabricated", body: page, gate: relevant, model: func(string) (string, error) { return reply(offer("Nobody", "Nobody gives anything.")), nil }},
		{name: "one good one fabricated", body: page, gate: relevant, model: func(string) (string, error) {
			return reply(offer("Example Books", excerpt), offer("Nobody", "Nobody gives anything.")), nil
		}},
		{name: "stale year", url: "https://publisher.example/2021-offers", body: page, gate: relevant, model: func(string) (string, error) { return reply(offer("Example Books", excerpt)), nil }},
		{name: "focused child", body: page, gate: relevant, opts: SourceOptions{Depth: 1, FocusMerchant: "Example Books"}, model: func(string) (string, error) { return reply(offer("Example Books", excerpt)), nil }},
		{name: "gate bypass", body: page, gate: relevant, opts: SourceOptions{BypassGate: true}, model: func(string) (string, error) { return reply(offer("Example Books", excerpt)), nil }},
		{name: "cached", body: page, gate: relevant, cached: true, model: func(string) (string, error) { return reply(offer("Example Books", excerpt)), nil }},
		{name: "unstated field", body: page, gate: relevant, model: func(string) (string, error) {
			return reply(strings.Replace(offer("Example Books", excerpt), `"valid_from":null`, `"valid_from":"2026-11-11"`, 1)), nil
		}},
		{name: "malformed neighbor", body: page, gate: relevant, model: func(string) (string, error) {
			return reply(`{"observed_merchant":"Broken"}`, offer("Example Books", excerpt)), nil
		}},
		{name: "section rejected", body: long, gate: relevant, model: func(text string) (string, error) {
			if strings.Contains(text, excerpt) {
				return reply(offer("Example Books", excerpt)), nil
			}
			return reply(offer("Bad Diner", "Bad Diner gives a made up meal.")), nil
		}},
		{name: "section call fails", body: long, gate: relevant, model: func(text string) (string, error) {
			if strings.Contains(text, excerpt) {
				return reply(offer("Example Books", excerpt)), nil
			}
			return "", errors.New("model down")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.url
			if raw == "" {
				raw = "https://publisher.example/offers"
			}
			target, err := ParsePublicSourceURL(raw)
			if err != nil {
				t.Fatal(err)
			}
			status, mimeType, maxBytes := tc.status, tc.mime, tc.maxBytes
			if status == 0 {
				status = 200
			}
			if mimeType == "" {
				mimeType = "text/html"
			}
			if maxBytes == 0 {
				maxBytes = 96 << 10
			}
			client := &http.Client{Transport: sourceFixtureTransport(func(req *http.Request) (*http.Response, error) {
				if tc.fetchErr != nil {
					return nil, tc.fetchErr
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {mimeType}}, Request: req,
					Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			var extractor SourceExtractor
			if tc.model != nil {
				extractor = sourceFixtureExtractor(func(_ context.Context, _, text string, _ json.RawMessage) (json.RawMessage, error) {
					out, err := tc.model(text)
					out = string(citing(json.RawMessage(out), text))
					return json.RawMessage(out), err
				})
			}
			opts := tc.opts
			opts.Limits = testLimits
			if tc.cached {
				first := checkPublicSource(context.Background(), client, target, tc.gate, extractor, maxBytes, opts, nil)
				opts.CachedDoc = &first
			}
			var trace strings.Builder
			describe := func(d SourceDocument) string {
				states := make([]string, 0, len(d.Candidates))
				for _, c := range d.Candidates {
					states = append(states, fmt.Sprintf("%s/%s%v%s", c.Listing.ObservedMerchant, c.State, c.MissingFields, c.DetailURL))
				}
				hash := d.ContentHash
				if len(hash) > 8 {
					hash = hash[:8]
				}
				issues := make([]string, 0, len(d.Issues))
				for _, issue := range d.Issues {
					issues = append(issues, fmt.Sprintf("%s/%s/%s/%s%s", issue.Level, issue.Stage, issue.Code, issue.Merchant, issue.Field))
				}
				return fmt.Sprintf("url=%s outcome=%s method=%q gate=%s/%s hash=%s bytes=%d focus=%q err=%q candidates=%v issues=%v",
					d.CanonicalURL, d.Outcome, d.Method, d.GateProvider, d.GateKind, hash, len(d.CleanedText), d.FocusMerchant, d.LastError, states, issues)
			}
			final := checkPublicSource(context.Background(), client, target, tc.gate, extractor, maxBytes, opts, func(ev StageEvent) {
				fmt.Fprintf(&trace, "%s %s %q depth=%d\n", ev.Stage, ev.State, ev.Summary, ev.Depth)
				if ev.Document != nil {
					fmt.Fprintf(&trace, "    %s preview=%d\n", describe(*ev.Document), len(ev.Document.TextPreview))
				}
			})
			fmt.Fprintf(&trace, "final %s\n", describe(final))
			got := "== " + tc.name + "\n" + trace.String()

			if os.Getenv("UPDATE_PIPELINE_TRACE") != "" {
				flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
				if tc.name == "fetch error" {
					flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
				}
				f, err := os.OpenFile(golden, flags, 0o644)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if _, err := f.WriteString(got); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(want), got) {
				t.Fatalf("trace changed:\n%s", got)
			}
		})
	}
}

func TestIncompleteResultsAreNotReused(t *testing.T) {
	passed := []SourceCandidate{{State: CandidateComplete}}
	for _, tc := range []struct {
		name   string
		cached SourceDocument
		want   bool
	}{
		{"complete", SourceDocument{Outcome: SourceCandidates, Candidates: passed}, true},
		{"field issue only", SourceDocument{Outcome: SourceCandidates, Candidates: passed, Issues: []SourceIssue{{Level: IssueField}}}, true},
		{"unread section", SourceDocument{Outcome: SourceCandidates, Candidates: passed, Issues: []SourceIssue{{Level: IssueSection}}}, false},
		{"nothing passed", SourceDocument{Outcome: SourceCandidates, Candidates: []SourceCandidate{{State: CandidateError}}}, false},
		{"blocked page", SourceDocument{Outcome: SourceIrrelevant}, true},
		{"overridden page", SourceDocument{Outcome: SourceCandidates, Candidates: passed, GateProvider: gateHumanOverride}, false},
		{"overridden page, no offers", SourceDocument{Outcome: SourceNoCandidates, GateProvider: gateHumanOverride}, false},
		{"failed run", SourceDocument{Outcome: SourceExtractionFailed}, false},
	} {
		tc.cached.ContentHash = "same"
		if got := reusableResult(SourceDocument{ContentHash: "same"}, SourceOptions{CachedDoc: &tc.cached}) != nil; got != tc.want {
			t.Errorf("%s: reused = %t, want %t", tc.name, got, tc.want)
		}
	}
}
