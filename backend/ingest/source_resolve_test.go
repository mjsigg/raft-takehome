package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

const resolvePage = `<main><h1>2026 Veterans Day deals</h1>
<h2>Ted's Bulletin – Free Tart</h2><p>Veterans receive a free tart on November 11, 2026.</p><p>All year, veterans get 10% off.</p>
<p>The Grill gives veterans a free burger.</p></main>`

// resolveCase is the free tart, saved from the page without its dates.
func resolveCase(t *testing.T) (SourceDocument, SourceCandidate, *linkedPage) {
	t.Helper()
	_, blocks := parseBlocks(t, resolvePage)
	doc := SourceDocument{CanonicalURL: "https://list.example/deals", Blocks: blocks, GateKind: "roundup", GateProvider: ai.ProviderJev}
	cites := Citations{Merchant: []BlockID{"b2"}, Offer: []BlockID{"b3"}, Details: []BlockID{}}
	c := SourceCandidate{State: CandidateError, Error: "Jev doubts this offer", Citations: &cites, DetailURL: "https://teds.example/veterans"}
	c.Listing.ObservedMerchant, c.Listing.OfferSummary = "Ted's Bulletin", "Free tart"
	c.Listing.Status = deals.StatusUnverified
	c.Evidence.Excerpt = citedText(cites, blocks)
	_, far := parseBlocks(t, `<main><h1>Ted's Bulletin</h1><p>Free tart on November 12, 2026 with a military ID.</p></main>`)
	return doc, c, LinkedPage(c.DetailURL, far, 1000)
}

func editItem(field string, value any, blocks ...string) map[string]any {
	if blocks == nil {
		blocks = []string{}
	}
	return map[string]any{"field": field, "value": value, "blocks": blocks}
}

// resolveReply builds a model reply in the edits-only format.
func resolveReply(t *testing.T, verdict string, edits []map[string]any, extra map[string]any) json.RawMessage {
	t.Helper()
	if edits == nil {
		edits = []map[string]any{}
	}
	reply := map[string]any{"assessment": "Checked reference against extracted offer.", "verdict": verdict, "edits": edits, "conflicts": []any{}}
	for k, v := range extra {
		reply[k] = v
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func conflict(page, linked string, pageBlock, linkedBlock string) map[string]any {
	return map[string]any{"conflicts": []any{map[string]any{"field": "stated_dates", "page_value": page, "page_blocks": []string{pageBlock},
		"linked_value": linked, "linked_blocks": []string{linkedBlock}}}}
}

type editJudgeFixture struct {
	offer func(ai.OfferClaim) (ai.OfferJudgment, error)
	edit  func(ai.ResolutionClaim) (ai.ResolutionJudgment, error)
}

func (f editJudgeFixture) JudgeOffer(_ context.Context, c ai.OfferClaim) (ai.OfferJudgment, error) {
	return f.offer(c)
}

func (f editJudgeFixture) JudgeResolution(_ context.Context, c ai.ResolutionClaim) (ai.ResolutionJudgment, error) {
	return f.edit(c)
}

func TestParseResolutionRefuses(t *testing.T) {
	doc, c, linked := resolveCase(t)
	other := SourceCandidate{Citations: &Citations{Offer: []BlockID{"b4"}}}
	doc.Candidates = []SourceCandidate{c, other}
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
		want string
	}{
		{"citing another saved offer's block", resolveReply(t, "fixed", []map[string]any{editItem("offer_summary", "10% off", "b4")}, nil), "states another offer"},
		{"summary from another block", resolveReply(t, "fixed", []map[string]any{editItem("offer_summary", "Burger", "b5")}, nil), "does not come from"},
		{"summary from linked page only", resolveReply(t, "fixed", []map[string]any{editItem("offer_summary", "Free tart with ID", "k2")}, nil), "does not come from"},
		{"source does not state value", resolveReply(t, "fixed", []map[string]any{editItem("stated_dates", "November 11, 2026", "b2")}, nil), "do not state"},
		{"invented block", resolveReply(t, "fixed", []map[string]any{editItem("stated_dates", "November 11, 2026", "b99")}, nil), "was not on that page"},
		{"merchant the page does not tie", resolveReply(t, "fixed", []map[string]any{editItem("observed_merchant", "The Grill", "b5")}, nil), "ties the offer"},
		{"duplicate field edit", resolveReply(t, "fixed", []map[string]any{editItem("stated_dates", "November 11, 2026", "b3"), editItem("stated_dates", "November 11", "b3")}, nil), "duplicate edit"},
		{"invalid date format", resolveReply(t, "fixed", []map[string]any{editItem("valid_from", "11/11/2026", "b3")}, nil), "YYYY-MM-DD"},
		{"redemption mode as location", resolveReply(t, "fixed", []map[string]any{editItem("location_scope", "dine-in only", "b3")}, nil), "redemption mode"},
		{"invalid scope", resolveReply(t, "fixed", []map[string]any{editItem("scope", "global", "b3")}, nil), "invalid scope"},
		{"refusal with edits", resolveReply(t, "not_an_offer", []map[string]any{editItem("stated_dates", "November 11, 2026", "b3")}, nil), "came with edits"},
		{"fixed with conflicts", resolveReply(t, "fixed", nil, conflict("November 11, 2026", "November 12, 2026", "b3", "k2")), "came with conflicts"},
		{"no assessment", resolveReply(t, "cannot_tell", nil, map[string]any{"assessment": " "}), "no assessment"},
		{"no conflicts", resolveReply(t, "pages_disagree", nil, nil), "at least one conflict"},
		{"unstated conflict", resolveReply(t, "pages_disagree", nil, conflict("November 10", "November 12, 2026", "b3", "k2")), "not stated"},
		{"conflict within one page", resolveReply(t, "pages_disagree", nil, conflict("November 11, 2026", "10%", "b3", "b4")), "not on that page"},
		{"same value twice", resolveReply(t, "pages_disagree", nil, conflict("2026", "2026", "b3", "k2")), "the same"},
		{"unknown verdict", resolveReply(t, "promote", nil, nil), "unknown verdict"},
		{"unknown json field", json.RawMessage(`{"assessment":"x","verdict":"not_an_offer","edits":[],"conflicts":[],"extra":1}`), "invalid resolution"},
	} {
		got, err := ParseResolution(tc.raw, c, doc, doc.Blocks, linked)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
	}
	if _, err := ParseResolution(resolveReply(t, "pages_disagree", nil, conflict("November 11, 2026", "x", "b3", "k2")), c, doc, doc.Blocks, nil); err == nil {
		t.Error("pages_disagree was accepted without a linked page")
	}
	uncited := c
	uncited.Citations = nil
	if _, err := ParseResolution(resolveReply(t, "fixed", nil, nil), uncited, doc, doc.Blocks, nil); err == nil {
		t.Error("an offer that cites nothing was fixed")
	}
}

func TestParseResolutionAccepts(t *testing.T) {
	doc, c, linked := resolveCase(t)
	parse := func(raw json.RawMessage) Resolution {
		t.Helper()
		got, err := ParseResolution(raw, c, doc, doc.Blocks, linked)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Edits from both pages: each change carries its own source, evidence stays split by page, and the saved offer is untouched.
	fixed := parse(resolveReply(t, "fixed", []map[string]any{
		editItem("stated_dates", "November 11, 2026", "b3"),
		editItem("year", 2026, "b3"),
		editItem("valid_from", "2026-11-11", "b3"),
		editItem("id_proof", "military ID", "k2"),
		editItem("offer_summary", "Free tart", "b3"), // no-op edit is ignored
	}, nil)).(FixedOffer)
	if len(fixed.Changes) != 4 || fixed.Changes[3].Field != ResolveIDProof || fixed.Changes[3].Old != "" || fixed.Changes[3].Sources[0].URL != c.DetailURL {
		t.Errorf("changes = %+v", fixed.Changes)
	}
	if fixed.Excerpt != c.Evidence.Excerpt || fixed.Linked == nil || !strings.Contains(fixed.Linked.Excerpt, "military ID") || strings.Contains(fixed.Excerpt, "military ID") {
		t.Errorf("evidence = %q, %+v", fixed.Excerpt, fixed.Linked)
	}
	for _, id := range fixed.Citations.Details {
		if strings.HasPrefix(string(id), linkedPrefix) {
			t.Errorf("a linked block %s was cited as the page's own", id)
		}
	}
	if c.Listing.StatedDates != nil {
		t.Error("the saved offer was mutated")
	}
	if fixed.Assessment == "" {
		t.Error("assessment was dropped")
	}

	// No edits keeps all saved values and original citations unchanged.
	category := deals.CategoryFoodDrink
	c.Listing.Category = &category
	same := parse(resolveReply(t, "fixed", nil, nil)).(FixedOffer)
	if len(same.Changes) != 0 || same.Listing.Category == nil || same.Linked != nil {
		t.Errorf("%+v", same)
	}

	// An edit with no blocks is dropped, and the saved value stays.
	dropped := parse(resolveReply(t, "fixed", []map[string]any{
		editItem("offer_summary", "A delicious free tart"),
		editItem("stated_dates", "November 11, 2026", "b3"),
	}, nil)).(FixedOffer)
	if dropped.Listing.OfferSummary != "Free tart" || len(dropped.Dropped) != 1 || len(dropped.Changes) != 1 {
		t.Errorf("%+v", dropped)
	}

	disagree := parse(resolveReply(t, "pages_disagree", nil, conflict("November 11, 2026", "November 12, 2026", "b3", "k2"))).(PagesDisagree)
	if s := disagree.Conflicts[0]; s.Page.Sources[0].URL != doc.CanonicalURL || s.Linked.Sources[0].URL != c.DetailURL || disagree.Assessment == "" {
		t.Errorf("%+v", disagree)
	}
	if _, ok := parse(resolveReply(t, "not_an_offer", nil, nil)).(NotAnOffer); !ok {
		t.Error("not_an_offer")
	}
	if _, ok := parse(resolveReply(t, "cannot_tell", nil, nil)).(CannotTell); !ok {
		t.Error("cannot_tell")
	}
}

func TestResolveOffer(t *testing.T) {
	doc, c, _ := resolveCase(t)
	client := &http.Client{Transport: sourceFixtureTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Request: req, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}

	// 1. No edits: Jev is NOT re-run and the existing hold stays.
	noEditsModel := sourceFixtureExtractor(func(_ context.Context, rules, text string, schema json.RawMessage) (json.RawMessage, error) {
		if !json.Valid(schema) || !strings.Contains(text, "b3 paragraph: Veterans receive") || !strings.Contains(text, "PROBLEM: Jev doubts this offer") {
			t.Errorf("prompt:\n%s", text)
		}
		if strings.Contains(text, "LINKED PAGE") {
			t.Error("an unreadable linked page was sent")
		}
		return resolveReply(t, "fixed", nil, nil), nil
	})
	neverJudge := editJudgeFixture{
		offer: func(ai.OfferClaim) (ai.OfferJudgment, error) {
			t.Error("offer judge was called on an unchanged offer")
			return ai.OfferJudgment{}, nil
		},
		edit: func(ai.ResolutionClaim) (ai.ResolutionJudgment, error) {
			t.Error("edit judge was called on an unchanged offer")
			return ai.ResolutionJudgment{}, nil
		},
	}
	opts := SourceOptions{Limits: testLimits, Judge: neverJudge, Gates: ai.OfferGates{Hold: 0.5, SupportWarn: 0.5, SupportHold: 0.2}}
	got, err := resolveOffer(context.Background(), client, noEditsModel, doc, c, opts)
	if err != nil {
		t.Fatal(err)
	}
	if fixed := got.(FixedOffer); fixed.StillDoubted != c.Error || fixed.EditJudgment != nil {
		t.Errorf("unchanged offer: %+v", fixed)
	}

	// 2. With an edit: both OfferJudge and EditJudge run.
	withEditModel := sourceFixtureExtractor(func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return resolveReply(t, "fixed", []map[string]any{editItem("stated_dates", "November 11, 2026", "b3")}, nil), nil
	})
	judged := editJudgeFixture{
		offer: func(ai.OfferClaim) (ai.OfferJudgment, error) {
			return ai.OfferJudgment{RightMerchant: 0.95, VeteransOffer: 0.96, Supported: 0.94}, nil
		},
		edit: func(claim ai.ResolutionClaim) (ai.ResolutionJudgment, error) {
			if len(claim.Edits) != 1 || claim.Edits[0].Field != "stated_dates" || claim.Assessment == "" {
				t.Errorf("unexpected claim: %+v", claim)
			}
			return ai.ResolutionJudgment{EditsSupported: 0.97, SameOffer: 0.98, FixesProblem: 0.95, Confidence: 0.95}, nil
		},
	}
	opts.Judge = judged
	got, err = resolveOffer(context.Background(), client, withEditModel, doc, c, opts)
	if err != nil {
		t.Fatal(err)
	}
	if fixed := got.(FixedOffer); fixed.StillDoubted != "" || fixed.EditJudgment == nil || fixed.EditJudgment.Confidence != 0.95 {
		t.Errorf("edited offer: %+v", fixed)
	}

	// 3. Evidence that is not on the saved page never reaches the model.
	c.Evidence.Excerpt = "altered"
	never := sourceFixtureExtractor(func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		t.Error("the model was called")
		return nil, errors.New("unreachable")
	})
	if _, err := resolveOffer(context.Background(), client, never, doc, c, opts); !errors.Is(err, deals.ErrInvalidInput) {
		t.Errorf("%v", err)
	}
}
