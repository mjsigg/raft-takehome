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

type judgeFixture func(ai.OfferClaim) (ai.OfferJudgment, error)

func (j judgeFixture) JudgeOffer(_ context.Context, c ai.OfferClaim) (ai.OfferJudgment, error) {
	return j(c)
}

// Overriding the page check must not wave its offers through.
func TestPageOverrideStillJudgesOffers(t *testing.T) {
	const quote = "Example Books gives 10% off every day."
	client := &http.Client{Transport: sourceFixtureTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Request: req,
			Body: io.NopCloser(strings.NewReader("<main><p>" + quote + "</p></main>"))}, nil
	})}
	model := sourceFixtureExtractor(func(_ context.Context, _, text string, _ json.RawMessage) (json.RawMessage, error) {
		return citing(json.RawMessage(`{"candidates":[{"observed_merchant":"Example Books","offer_summary":"10% off","scope":null,"category":null,"stated_dates":null,"year":null,"valid_from":null,"valid_through":null,"eligibility":[],"requires_id":null,"id_proof":null,"location_scope":null,"supporting_excerpt":"`+quote+`"}]}`), text), nil
	})
	blocked := gateFixture(func() (ai.SourceGateResult, error) {
		return ai.SourceGateResult{Kind: "unrelated", Provider: ai.ProviderJev}, nil
	})
	judge := judgeFixture(func(ai.OfferClaim) (ai.OfferJudgment, error) {
		return ai.OfferJudgment{RightMerchant: 0.9, VeteransOffer: 0.05, Supported: 0.9}, nil
	})
	target, err := ParsePublicSourceURL("https://publisher.example/year-round")
	if err != nil {
		t.Fatal(err)
	}
	doc := checkPublicSource(context.Background(), client, target, blocked, model, 96<<10,
		SourceOptions{Limits: testLimits, BypassGate: true, PageOverride: &deals.Override{Username: "sam", Reason: "look anyway"}, CachedDoc: &SourceDocument{GateKind: "unrelated", GateConfidence: new(float64)}, Judge: judge, Gates: ai.OfferGates{Hold: 0.5, SupportWarn: 0.5, SupportHold: 0.2}}, nil)
	if doc.Override == nil || doc.Override.Username != "sam" || doc.Override.Problem != "page check said unrelated (0.00)" {
		t.Fatalf("page override was not recorded: %+v", doc.Override)
	}
	// Running the page again without an override faces the page check, even though the text is unchanged.
	again := checkPublicSource(context.Background(), client, target, blocked, model, 96<<10, SourceOptions{Limits: testLimits, CachedDoc: &doc}, nil)
	if again.Outcome != SourceIrrelevant || again.GateProvider != ai.ProviderJev || again.Override != nil {
		t.Fatalf("an earlier override was reused: %s %s %+v", again.Outcome, again.GateProvider, again.Override)
	}
	if len(doc.Candidates) != 1 || doc.Candidates[0].State != CandidateError || !doc.Candidates[0].Overridable {
		t.Fatalf("%+v", doc.Candidates)
	}
}

func TestJudgeOffers(t *testing.T) {
	names := []string{"Good", "Merchant", "Concert", "Claim", "Down", "Panic", "Rejected", "Unsure"}
	var candidates []SourceCandidate
	for _, n := range names {
		c := SourceCandidate{State: CandidateIncomplete, MissingFields: []string{"scope"}}
		c.Listing.ObservedMerchant, c.Evidence.Excerpt = n, n+" gives a free item."
		candidates = append(candidates, c)
	}
	candidates[6].State, candidates[6].Error = CandidateError, "not on the page"
	page := strings.Repeat("é", 2000) + strings.Join(names, " gives a free item. ") + " gives a free item."
	judge := judgeFixture(func(c ai.OfferClaim) (ai.OfferJudgment, error) {
		if !strings.Contains(c.PageText, c.Quote) || len([]rune(c.PageText)) > 2*judgeMargin+100 {
			t.Errorf("%s: bad context", c.Merchant)
		}
		v := ai.OfferJudgment{RightMerchant: 0.9, VeteransOffer: 0.9, Supported: 0.5}
		switch c.Merchant {
		case "Merchant":
			v.RightMerchant = 0.1
		case "Concert":
			v.VeteransOffer = 0.1
		case "Claim":
			v.Supported = 0.19
		case "Unsure":
			v.Supported = 0.2
		case "Down":
			return v, errors.New("down")
		case "Panic":
			panic("boom")
		case "Rejected":
			t.Error("a rejected offer was judged")
		}
		return v, nil
	})
	limits := testLimits
	issues := judgeOffers(context.Background(), candidates, page, SourceOptions{Limits: limits, Judge: judge, Gates: ai.OfferGates{Hold: 0.5, SupportWarn: 0.5, SupportHold: 0.2}})
	want := []string{"", "wrong_merchant", "not_a_veterans_day_offer", "claim_not_supported", "could not be judged", "judging crashed", "not on the page", ""}
	for i, c := range candidates {
		if (c.State == CandidateError) != (want[i] != "") || !strings.Contains(c.Error, want[i]) {
			t.Errorf("%s: %s %q", names[i], c.State, c.Error)
		}
	}
	if len(issues) != 6 || candidates[0].Judgment == nil || candidates[0].Warning != "" || candidates[7].Warning == "" {
		t.Errorf("issues = %+v", issues)
	}
	if judgeOffers(context.Background(), candidates[:1], page, SourceOptions{Limits: limits}) != nil || candidates[0].State == CandidateError {
		t.Error("no judge must change nothing")
	}
}
