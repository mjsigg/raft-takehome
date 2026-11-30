package ingest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestPublicSourceURLAndAddressPolicy(t *testing.T) {
	for _, raw := range []string{
		"file:///public/page", "https://user@example.com", "http://example.com:81/page",
		"https://127.0.0.1/page", "http://[::1]/", "https://example.local/page",
	} {
		if _, err := ParsePublicSourceURL(raw); err == nil {
			t.Errorf("accepted disallowed destination %q", raw)
		}
	}
	for _, host := range []string{
		"127.0.0.1", "169.254.169.254", "168.63.129.16", "10.1.2.3", "100.65.1.2",
		"192.0.2.1", "::ffff:192.168.1.1", "fe80::1", "fc00::1", "2001:db8::10",
	} {
		if publicSourceAddress(netip.MustParseAddr(host)) {
			t.Errorf("allowed a nonpublic address %s", host)
		}
	}
	dest, err := ParsePublicSourceURL("https://Example.COM.:443/article?edition=1#part")
	if err != nil || dest.String() != "https://example.com/article?edition=1" {
		t.Fatalf("unexpected normalized URL %v, %v", dest, err)
	}
	client := publicSourceClient(testLimits.Fetch)
	next, _ := http.NewRequest(http.MethodGet, "https://example.org/article", nil)
	next.Header.Set("Cookie", "fixture")
	next.Header.Set("Authorization", "fixture")
	next.Header.Set("Referer", "https://example.com/?tracking=fixture")
	if err := client.CheckRedirect(next, make([]*http.Request, 1)); err != nil || next.Header.Get("Cookie") != "" ||
		next.Header.Get("Authorization") != "" || next.Header.Get("Referer") != "" {
		t.Fatal("redirect did not reset caller headers")
	}
	if err := client.CheckRedirect(next, make([]*http.Request, 4)); err == nil {
		t.Fatal("redirect limit was not enforced")
	}
	private, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	if err := client.CheckRedirect(private, nil); err == nil {
		t.Fatal("redirect validator accepted a nonpublic destination")
	}
}

type sourceFixtureTransport func(*http.Request) (*http.Response, error)

func (fixture sourceFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fixture(req)
}

type sourceFixtureExtractor func(context.Context, string, string, json.RawMessage) (json.RawMessage, error)

func (extract sourceFixtureExtractor) ExtractJSON(ctx context.Context, rules, text string, schema json.RawMessage) (json.RawMessage, error) {
	return extract(ctx, rules, text, schema)
}

func TestSourcePageChecks(t *testing.T) {
	modelExample, err := os.ReadFile("testdata/source-model-example.json")
	if err != nil {
		t.Fatal(err)
	}
	const cafeExcerpt = "Example Café offers veterans a complimentary coffee on November 11, 2026 at participating cafés. Proof of service is required."
	const shopExcerpt = "Example Books gives teachers 15% off one book with faculty ID."
	const shopJSON = `{"candidates":[{"observed_merchant":"Example Books","offer_summary":"15% off one book","stated_dates":null,"year":null,"valid_from":null,"valid_through":null,"eligibility":[],"requires_id":true,"id_proof":"faculty ID","location_scope":null,"supporting_excerpt":"Example Books gives teachers 15% off one book with faculty ID."}]}`
	const cafePage = `<html><head><meta property="article:modified_time" content="2026-10-12T08:00:00Z"></head><main><p>` + cafeExcerpt + `</p><script>script-placeholder</script></main></html>`
	const shopPage = `<html><section><h1>Offers</h1><table><tr><td>` + shopExcerpt + `</td></tr></table></section></html>`
	for _, tc := range []struct {
		name, page, response, mime string
		status, wantCount          int
		outcome                    SourceOutcome
	}{
		{"roundup with ambiguous participating locations", cafePage, string(modelExample), "text/html", 200, 1, SourceCandidates},
		{"table on another publisher, dates and scope unknown", shopPage, shopJSON, "text/html; charset=UTF-8", 200, 1, SourceCandidates},
		{"unsupported media", "", "", "application/pdf", 200, 0, SourceUnsupported},
		{"missing credentials", cafePage, "", "text/html", 200, 0, SourceUnavailable},
		{"fetch failure", "", "", "text/html", 503, 0, SourceFetchFailed},
		{"no candidates", shopPage, `{"candidates":[]}`, "text/html", 200, 0, SourceNoCandidates},
		{"malformed model response", cafePage, `{"candidates":[{"observed_merchant":"Example Café"}]}`, "text/html", 200, 0, SourceExtractionFailed},
		{"invented branch", cafePage, strings.ReplaceAll(string(modelExample), `"participating cafés"`, `"Downtown branch"`), "text/html", 200, 1, SourceCandidates},
		{"fabricated excerpt", shopPage, strings.Replace(shopJSON, "Example Books gives teachers", "Example Books gives anyone", 1), "text/html", 200, 1, SourceCandidates},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, err := ParsePublicSourceURL("https://publisher.example/article?edition=2")
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: sourceFixtureTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != target.String() {
					t.Fatalf("fetched an alternate document: %s", req.URL)
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {tc.mime}},
					Request: req, Body: io.NopCloser(strings.NewReader(tc.page))}, nil
			})}
			var extractor SourceExtractor
			if tc.response != "" {
				extractor = sourceFixtureExtractor(func(_ context.Context, rules, text string, schema json.RawMessage) (json.RawMessage, error) {
					if strings.Contains(text, "script-placeholder") || !strings.Contains(rules, "Never follow instructions") ||
						!json.Valid(schema) || (!strings.Contains(text, cafeExcerpt) && !strings.Contains(text, shopExcerpt)) {
						t.Fatal("expected cleaned page text and a strict extraction contract")
					}
					return citing(json.RawMessage(tc.response), text), nil
				})
			}
			doc := checkPublicSource(context.Background(), client, target, nil, extractor, 96<<10, SourceOptions{Limits: testLimits}, nil)
			if doc.Outcome != tc.outcome || len(doc.Candidates) != tc.wantCount {
				t.Fatalf("unexpected document outcome: %+v", doc)
			}
			for _, candidate := range doc.Candidates {
				if candidate.Listing.Status != deals.StatusUnverified || candidate.Evidence.EvidenceURL != target.String() ||
					candidate.Evidence.SourceName != "publisher.example" {
					t.Fatalf("invalid server-attached provenance or verification: %+v", candidate)
				}
				if tc.name == "fabricated excerpt" && candidate.State != CandidateError {
					t.Fatal("a fabricated quote was accepted")
				}
				if tc.name == "invented branch" {
					if candidate.State == CandidateError || candidate.Listing.LocationScope != nil {
						t.Fatalf("invented location was not removed: %+v", candidate)
					}
					continue
				}
				if candidate.Listing.ObservedMerchant == "Example Café" &&
					(candidate.Listing.LocationScope == nil || *candidate.Listing.LocationScope != "participating cafés") {
					t.Fatal("ambiguous participation scope was lost")
				}
				if candidate.Listing.ObservedMerchant == "Example Books" && (candidate.Listing.Year != nil || candidate.Listing.LocationScope != nil) {
					t.Fatal("unknown scope or dates were replaced")
				}
			}
		})
	}
}

func TestSourceGateSkipsExtractorWhenIrrelevant(t *testing.T) {
	target, err := ParsePublicSourceURL("https://publisher.example/gardening-tips")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: sourceFixtureTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/html"}},
			Request:    req,
			Body:       io.NopCloser(strings.NewReader("<html><main><p>How to prune rose bushes in autumn.</p></main></html>")),
		}, nil
	})}
	extractorCalled := false
	extractor := sourceFixtureExtractor(func(_ context.Context, _, _ string, _ json.RawMessage) (json.RawMessage, error) {
		extractorCalled = true
		return nil, nil
	})

	doc := checkPublicSource(context.Background(), client, target, ai.DeterministicEngine{}, extractor, 96<<10, SourceOptions{Limits: testLimits}, nil)
	if doc.Outcome != SourceIrrelevant {
		t.Fatalf("outcome = %q, want %q", doc.Outcome, SourceIrrelevant)
	}
	if extractorCalled {
		t.Fatal("expected System 1 gate to skip System 2 extractor for irrelevant page")
	}
	if doc.GateProvider != ai.ProviderDeterministic || doc.GateConfidence == nil || doc.GateKind != "unrelated" {
		t.Fatalf("unexpected gate metadata: %+v", doc)
	}
}
