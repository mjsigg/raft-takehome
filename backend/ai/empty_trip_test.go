package ai_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

// The screen loops over these lists, so a trip with no stops must send them empty, not null.
func TestEmptyItinerarySendsEmptyLists(t *testing.T) {
	nowhere := []deals.NavigatorDeal{{BusinessID: "a", BusinessName: "Nowhere Cafe", Scope: deals.ScopeNationalFranchise,
		Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "Free coffee"}}
	for name, tc := range map[string]struct {
		req        ai.ItineraryRequest
		candidates []deals.NavigatorDeal
	}{
		"no location found near the start": {ai.ItineraryRequest{Start: &deals.Coords{Lat: 29.42, Lon: -98.49}}, nowhere},
		"no deals, with a start":           {ai.ItineraryRequest{Start: &deals.Coords{Lat: 29.42, Lon: -98.49}}, nil},
		"no deals, without a start":        {ai.ItineraryRequest{}, nil},
	} {
		plan, err := ai.DeterministicEngine{}.PlanItinerary(context.Background(), tc.req, tc.candidates)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		body, err := json.Marshal(plan)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, f := range plan.Factors {
			if (f.Key == "distance" || f.Key == "travel" || f.Key == "hours") && f.Use == ai.FactorUsed {
				t.Errorf("%s: %s is marked used with no stops", name, f.Key)
			}
		}
		if len(tc.candidates) > 0 && !strings.Contains(plan.Summary, "within about 15 miles") {
			t.Errorf("%s: summary blames the wrong thing: %s", name, plan.Summary)
		}
		if !strings.Contains(string(body), `"stops":[]`) || strings.Contains(string(body), `"factors":null`) {
			t.Errorf("%s: %s", name, body)
		}
	}
}
