package ai_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestItineraryKeepsDealLinksAndStatesItsFactors(t *testing.T) {
	candidates := []deals.NavigatorDeal{
		{ListingID: "l1", BusinessID: "cafe", BusinessName: "Cafe", Scope: deals.ScopeNationalFranchise, Category: deals.CategoryFoodDrink,
			Status: deals.StatusActive, OfferSummary: "Free coffee", EvidenceURL: "https://example.org/offers", SourceName: "example.org"},
		{ListingID: "l2", BusinessID: "gone", BusinessName: "Gone", Scope: deals.ScopeNationalFranchise, Category: deals.CategoryFoodDrink,
			Status: deals.StatusActive, OfferSummary: "$5 off"},
	}
	req := ai.ItineraryRequest{
		Start:    &deals.Coords{Lat: 29.42, Lon: -98.49},
		Branches: map[string]ai.StopPlace{"Cafe": {Coords: deals.Coords{Lat: 29.43, Lon: -98.49}}},
	}
	plan, err := ai.DeterministicEngine{}.PlanItinerary(context.Background(), req, candidates)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plan.Stops) != 1 || plan.Stops[0].ListingID != "l1" || plan.Stops[0].EvidenceURL != "https://example.org/offers" || plan.Stops[0].SourceName != "example.org" {
		t.Fatalf("stop lost its deal links: %+v", plan.Stops)
	}

	factors := func(weather *deals.HistoricalWeather, problem string) map[string]ai.PlanFactor {
		got := plan
		got.AddWeather(weather, problem)
		byKey := make(map[string]ai.PlanFactor)
		for _, f := range got.Factors {
			byKey[f.Key] = f
		}
		return byKey
	}
	with := factors(&deals.HistoricalWeather{AvgHighF: 71.4, AvgLowF: 49.2, PrecipChancePct: 40, YearsSampled: 5}, "")
	if f := with["deals"]; f.Use != ai.FactorUsed || !strings.Contains(f.Detail, "2 businesses matched") || !strings.Contains(f.Detail, "1 had a location") {
		t.Errorf("deals factor = %+v", f)
	}
	// Weather is shown but must never be presented as having shaped the route, or as a forecast.
	if f := with["weather"]; f.Use != ai.FactorContext || !strings.Contains(f.Detail, "2 of 5") || !strings.Contains(f.Detail, "not a forecast") {
		t.Errorf("weather factor = %+v", f)
	}
	if f := with["travel"]; f.Use != ai.FactorUsed || !strings.Contains(f.Detail, "Not road or traffic data") {
		t.Errorf("travel factor = %+v", f)
	}
	// This stop has no readable hours, so hours must not be claimed as used.
	if f := with["hours"]; f.Use != ai.FactorNotChecked || !strings.Contains(f.Detail, "0 of 1") {
		t.Errorf("hours factor = %+v", f)
	}
	for _, key := range []string{"traffic", "news"} {
		if with[key].Use != ai.FactorNotChecked {
			t.Errorf("%s factor = %+v, want not checked", key, with[key])
		}
	}
	if f := factors(nil, "open-meteo returned HTTP 500")["weather"]; f.Use != ai.FactorNotChecked || !strings.Contains(f.Detail, "HTTP 500") {
		t.Errorf("failed weather lookup = %+v", f)
	}
	if plan.Weather != nil {
		t.Error("adding weather to a copy changed the original")
	}
}
