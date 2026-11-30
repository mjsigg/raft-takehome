package ingest

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/config"
)

// keyCase is one saved page (or part of one) with every offer on it, labeled from its text.
type keyCase struct {
	File      string     `json:"file"`
	Source    string     `json:"source"`
	Kind      string     `json:"kind"`
	Year      int        `json:"year"`
	Focus     string     `json:"focus"`
	Offers    []keyOffer `json:"offers"`
	NotOffers []string   `json:"not_offers"` // merchants the text says have no offer
}

// keyOffer holds what the page says. Null means the page does not say; Skip lists fields whose
// right answer is debatable, so they are not graded.
type keyOffer struct {
	Merchant    string          `json:"merchant"`
	Match       string          `json:"match"` // phrase that identifies this offer
	Quote       string          `json:"quote"` // part of the block that states it
	Dates       string          `json:"dates"`
	Year        int             `json:"year"`
	Eligibility EligibilityTags `json:"eligibility"`
	RequiresID  *bool           `json:"requires_id"`
	IDProof     *string         `json:"id_proof"`
	Location    *string         `json:"location"`
	Skip        []string        `json:"skip"`
}

func loadAnswerKey(t *testing.T) ([]keyCase, []SourceDocument) {
	t.Helper()
	raw, err := os.ReadFile("testdata/answer-key/key.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []keyCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	docs := make([]SourceDocument, len(cases))
	for i, c := range cases {
		page, err := os.ReadFile("testdata/answer-key/" + c.File)
		if err != nil {
			t.Fatal(err)
		}
		root, blocks := parseBlocks(t, string(page))
		docs[i] = SourceDocument{CanonicalURL: c.Source, CleanedText: visibleNodeText(root), Blocks: blocks, GateKind: c.Kind, GateProvider: ai.ProviderJev}
	}
	return cases, docs
}

// TestAnswerKeyCitations needs no model: every labeled offer must be accepted for its own merchant
// from the block that states it, and on a roundup for no other.
func TestAnswerKeyCitations(t *testing.T) {
	cases, docs := loadAnswerKey(t)
	for i, c := range cases {
		for _, o := range c.Offers {
			at := slices.IndexFunc(docs[i].Blocks, func(b Block) bool { return strings.Contains(foldText(b.Text), foldText(o.Quote)) })
			if at < 0 {
				t.Errorf("%s: no block states it", o.Merchant)
				continue
			}
			named := slices.IndexFunc(docs[i].Blocks, func(b Block) bool { return containsName(foldText(b.Text), foldText(o.Merchant)) })
			accept := func(merchant string) error {
				raw, err := json.Marshal(map[string]any{"observed_merchant": merchant, "offer_summary": "x", "scope": nil, "category": nil,
					"stated_dates": nil, "year": nil, "valid_from": nil, "valid_through": nil, "eligibility": []string{}, "requires_id": nil, "id_proof": nil, "location_scope": nil,
					"merchant_blocks": []BlockID{docs[i].Blocks[max(named, 0)].ID}, "offer_blocks": []BlockID{docs[i].Blocks[at].ID}, "detail_blocks": []BlockID{}})
				if err != nil {
					t.Fatal(err)
				}
				_, err = ParseCitedOffer(raw, docs[i].Blocks, docs[i])
				return err
			}
			if err := accept(o.Merchant); err != nil {
				t.Errorf("%s: %v", o.Merchant, err)
			}
			for _, other := range c.Offers {
				if c.Kind != kindSingleVenue && other.Merchant != o.Merchant && accept(other.Merchant) == nil {
					t.Errorf("%s: accepted the offer of %s", other.Merchant, o.Merchant)
				}
			}
		}
	}
}

// TestAnswerKeyLive grades the live pipeline on the labeled offers (`make answer-key`). It calls
// Claude and Jev, reports without judging, and fails only if setup fails.
func TestAnswerKeyLive(t *testing.T) {
	runs, _ := strconv.Atoi(os.Getenv("ANSWER_KEY_LIVE"))
	if runs < 1 {
		t.Skip("set ANSWER_KEY_LIVE to a number of runs to call Claude")
	}
	t.Setenv("DATABASE_URL", "postgres://unused")
	cfg, err := config.Load("../../config/app.yaml", "")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := ai.NewService(cfg)
	if err != nil || svc.Extractor == nil {
		t.Fatalf("no extractor: %v", err)
	}
	limits := testLimits
	limits.ChunkMaxChars = cfg.Ingest.ChunkMaxChars
	cases, docs := loadAnswerKey(t)

	pipelines := []struct {
		name    string
		extract func(ctx context.Context, c keyCase, doc SourceDocument) ([]SourceCandidate, error)
	}{
		{"live", func(ctx context.Context, c keyCase, doc SourceDocument) ([]SourceCandidate, error) {
			out, stop := normalizeOffers(ctx, svc.Extractor, sourceText{cleaned: doc.CleanedText, blocks: doc.Blocks, year: c.Year}, doc,
				SourceOptions{FocusMerchant: c.Focus, Limits: limits, Judge: svc.OfferJudge,
					Gates: ai.OfferGates{Hold: cfg.AI.OfferGate, SupportWarn: cfg.AI.OfferGate, SupportHold: cfg.AI.SupportHold}})
			if stop != nil {
				return nil, stop.err
			}
			return out.candidates, nil
		}},
	}
	fields := []string{"dates", "year", "eligibility", "requires_id", "id_proof", "location"}
	for _, p := range pipelines {
		if only := os.Getenv("ANSWER_KEY_PIPELINE"); only != "" && only != p.name {
			continue
		}
		total, found, passed, extra, rejected, failed := 0, 0, 0, 0, 0, 0
		right, graded := map[string]int{}, map[string]int{}
		for range runs {
			for i, c := range cases {
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				candidates, err := p.extract(ctx, c, docs[i])
				cancel()
				total += len(c.Offers)
				if err != nil {
					failed++
					t.Logf("%s %s CALL FAILED: %v", p.name, c.File, err)
					continue
				}
				used := make([]bool, len(candidates))
				for _, o := range c.Offers {
					at := -1
					for j, cand := range candidates {
						got, want := normalizeMerchant(cand.Listing.ObservedMerchant), normalizeMerchant(o.Merchant)
						if !used[j] && got != "" && (strings.Contains(got, want) || strings.Contains(want, got)) &&
							strings.Contains(foldText(cand.Evidence.Excerpt+" "+cand.Listing.OfferSummary), foldText(o.Match)) {
							at = j
							break
						}
					}
					if at < 0 {
						t.Logf("%s MISSED %s (%s)", p.name, o.Merchant, o.Match)
						continue
					}
					found++
					used[at] = true
					cand := candidates[at]
					if cand.State == CandidateError {
						rejected++
						t.Logf("%s REJECTED %s: %s", p.name, o.Merchant, cand.Error)
						continue
					}
					passed++
					grade := func(field string, ok bool, got any) {
						if slices.Contains(o.Skip, field) {
							return
						}
						graded[field]++
						if ok {
							right[field]++
						} else {
							t.Logf("%s WRONG %s %s: got %v", p.name, o.Merchant, field, got)
						}
					}
					says := func(got, want *string) bool {
						if got == nil || want == nil {
							return got == nil && want == nil
						}
						return strings.Contains(foldText(*got), foldText(*want))
					}
					text := func(s *string) string {
						if s == nil {
							return "null"
						}
						return *s
					}
					l := cand.Listing
					grade("dates", says(l.StatedDates, &o.Dates), text(l.StatedDates))
					year := 0
					if l.Year != nil {
						year = *l.Year
					}
					grade("year", year == o.Year, year)
					slices.Sort(l.Eligibility)
					want := slices.Clone(o.Eligibility)
					slices.Sort(want)
					grade("eligibility", slices.Equal(l.Eligibility, want), l.Eligibility)
					needsID := func(b *bool) bool { return b != nil && *b } // null and false both mean no ID is stated
					grade("requires_id", needsID(l.RequiresID) == needsID(o.RequiresID), needsID(l.RequiresID))
					grade("id_proof", says(l.IDProof, o.IDProof), text(l.IDProof))
					grade("location", says(l.LocationScope, o.Location), text(l.LocationScope))
				}
				for j, cand := range candidates {
					if !used[j] {
						extra++
						t.Logf("%s EXTRA %s [%s] %s %q", p.name, cand.Listing.ObservedMerchant, cand.State, cand.Error, cand.Evidence.Excerpt)
					}
				}
			}
		}
		t.Logf("TOTAL %s, %s, %d run(s): %d labeled, %d found, %d passed, %d rejected, %d extra, %d failed calls",
			p.name, cfg.AI.ExtractionModel, runs, total, found, passed, rejected, extra, failed)
		for _, f := range fields {
			t.Logf("TOTAL %s %-12s %d/%d", p.name, f, right[f], graded[f])
		}
	}
}
