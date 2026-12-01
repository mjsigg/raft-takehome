package ai_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestDeterministicGrade(t *testing.T) {
	eng := ai.DeterministicEngine{}
	j, err := eng.Grade(context.Background(), ai.GradeSnapshot{
		ListingID:       "00000000-0000-0000-0000-000000000001",
		BusinessID:      "starbucks",
		BusinessName:    "Starbucks",
		Scope:           deals.ScopeNationalFranchise,
		Category:        deals.CategoryFoodDrink,
		Year:            2026,
		OfferSummary:    "Free tall coffee",
		Status:          deals.StatusActive,
		ActiveYears:     []int{2022, 2023, 2024, 2025, 2026},
		DistinctSources: 2,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if j.PredictedGrade != deals.GradeConfirmed {
		t.Fatalf("got grade %q, want confirmed", j.PredictedGrade)
	}
	if j.Confidence < 0.90 {
		t.Fatalf("expected high confidence >= 0.90, got %f", j.Confidence)
	}
}

func TestDeterministicItineraryAndGoogleMapsURL(t *testing.T) {
	eng := ai.DeterministicEngine{}
	candidates := []deals.NavigatorDeal{
		{
			BusinessID:   "chilis",
			BusinessName: "Chili's",
			Scope:        deals.ScopeNationalFranchise,
			Category:     deals.CategoryFoodDrink,
			Metro:        deals.MetroSanAntonio,
			Address:      "849 E Commerce St",
			Coords:       deals.Coords{Lat: 29.4241, Lon: -98.4848},
			TimeWindow:   deals.TimeWindowEvening,
			IDRequired:   deals.IDProofMilitaryID,
			Status:       deals.StatusActive,
			OfferSummary: "Free entrée",
		},
		{
			BusinessID:   "alamo-coffee-co",
			BusinessName: "Alamo Coffee Co.",
			Scope:        deals.ScopeLocal,
			Category:     deals.CategoryFoodDrink,
			Metro:        deals.MetroSanAntonio,
			Address:      "1420 Grayson St",
			Coords:       deals.Coords{Lat: 29.4445, Lon: -98.4754},
			TimeWindow:   deals.TimeWindowMorning,
			IDRequired:   deals.IDProofVACard,
			Status:       deals.StatusActive,
			OfferSummary: "Free coffee + pastry",
		},
	}

	plan, err := eng.PlanItinerary(context.Background(), ai.ItineraryRequest{
		Metro:    deals.MetroSanAntonio,
		MaxStops: 5,
	}, candidates)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plan.Stops) != 2 {
		t.Fatalf("got %d stops, want 2", len(plan.Stops))
	}
	if plan.Stops[0].BusinessName != "Alamo Coffee Co." {
		t.Fatalf("expected morning stop first, got %q", plan.Stops[0].BusinessName)
	}
	if !strings.HasPrefix(plan.GoogleMapsURL, "https://www.google.com/maps/dir/?") {
		t.Fatalf("unexpected google maps url: %q", plan.GoogleMapsURL)
	}
}

func TestItineraryConditions(t *testing.T) {
	chain := func(id, offer string, proof deals.IDProof) deals.NavigatorDeal {
		return deals.NavigatorDeal{BusinessID: deals.BusinessID(id), BusinessName: id, Scope: deals.ScopeNationalFranchise,
			Category: deals.CategoryFoodDrink, IDRequired: proof, Status: deals.StatusActive, OfferSummary: offer}
	}
	candidates := []deals.NavigatorDeal{
		chain("a-small", "$5 off", deals.IDProofNoneStated),
		chain("b-big", "$30 off", deals.IDProofAnyProof),
		chain("c-dd214", "$40 off", deals.IDProofDD214),
	}
	plan := func(req ai.ItineraryRequest) []string {
		got, err := ai.DeterministicEngine{}.PlanItinerary(context.Background(), req, candidates)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.GoogleMapsURL != "" {
			t.Fatalf("stops without coordinates got a maps link: %q", got.GoogleMapsURL)
		}
		names := make([]string, len(got.Stops))
		for i, s := range got.Stops {
			names[i] = s.BusinessName
		}
		return names
	}
	for name, tc := range map[string]struct {
		req  ai.ItineraryRequest
		want string
	}{
		"metro keeps chains, ties by name": {ai.ItineraryRequest{Metro: deals.MetroSanAntonio}, "a-small,b-big,c-dd214"},
		"held id filters the others":       {ai.ItineraryRequest{HeldIDs: []deals.IDProof{deals.IDProofMilitaryID}}, "a-small,b-big"},
		"stop limit keeps the best":        {ai.ItineraryRequest{MaxStops: 1}, "a-small"},
	} {
		if got := strings.Join(plan(tc.req), ","); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}

func TestItineraryRoutePlotsNearestFirst(t *testing.T) {
	var candidates []deals.NavigatorDeal
	for _, name := range []string{"far", "near", "near-again", "nowhere"} {
		candidates = append(candidates, deals.NavigatorDeal{BusinessID: deals.BusinessID(name), BusinessName: name,
			Scope: deals.ScopeNationalFranchise, Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "$5 off"})
	}
	got, err := ai.DeterministicEngine{}.PlanItinerary(context.Background(), ai.ItineraryRequest{
		Start: &deals.Coords{Lat: 29.42, Lon: -98.49},
		Branches: map[string]ai.StopPlace{
			"far":  {Coords: deals.Coords{Lat: 29.60, Lon: -98.49}},
			"near": {Coords: deals.Coords{Lat: 29.43, Lon: -98.49}},
			// Same building under a second listing name.
			"near-again": {Coords: deals.Coords{Lat: 29.43, Lon: -98.49}},
		},
	}, candidates)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got.Stops) != 2 || got.Stops[0].BusinessName != "near" || got.Stops[1].BusinessName != "far" {
		t.Fatalf("got %+v, want near then far, without the unlocated stop", got.Stops)
	}
	if !got.Stops[0].NameMatched || got.TotalMiles <= got.Stops[0].LegMiles || got.GoogleMapsURL == "" {
		t.Fatalf("missing match label, distance or maps link: %+v", got)
	}
}

func TestItineraryRouteBreaksTiesByDistance(t *testing.T) {
	var candidates []deals.NavigatorDeal
	for _, name := range []string{"a-far", "z-near"} {
		candidates = append(candidates, deals.NavigatorDeal{BusinessID: deals.BusinessID(name), BusinessName: name,
			Scope: deals.ScopeNationalFranchise, Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "$5 off"})
	}
	got, err := ai.DeterministicEngine{}.PlanItinerary(context.Background(), ai.ItineraryRequest{
		MaxStops: 1,
		Start:    &deals.Coords{Lat: 29.42, Lon: -98.49},
		Branches: map[string]ai.StopPlace{
			"a-far":  {Coords: deals.Coords{Lat: 29.60, Lon: -98.49}},
			"z-near": {Coords: deals.Coords{Lat: 29.43, Lon: -98.49}},
		},
	}, candidates)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got.Stops) != 1 || got.Stops[0].BusinessName != "z-near" {
		t.Fatalf("got %+v, want the nearer of two equal offers", got.Stops)
	}
}

func TestItineraryRanksMoreRecordedYearsFirst(t *testing.T) {
	deal := func(name string, years ...int) deals.NavigatorDeal {
		return deals.NavigatorDeal{BusinessID: deals.BusinessID(name), BusinessName: name, Scope: deals.ScopeNationalFranchise,
			Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "$5 off",
			RecordedYears: years, HistoryStrength: deals.HistoryStrengthFor(years)}
	}
	got := ai.RankedStops(ai.ItineraryRequest{}, []deals.NavigatorDeal{deal("a-one", 2026), deal("z-two", 2021, 2026)})
	if len(got) != 2 || got[0].BusinessName != "z-two" || got[0].HistoryStrength != deals.HistoryMedium || len(got[0].RecordedYears) != 2 {
		t.Fatalf("got %+v, want the business with two recorded years first, with its history", got)
	}
}

func TestItineraryPlansUnverifiedOffersOnlyWhenAsked(t *testing.T) {
	var candidates []deals.NavigatorDeal
	for name, status := range map[string]deals.ListingStatus{"a-active": deals.StatusActive, "b-unverified": deals.StatusUnverified,
		"c-conflicting": deals.StatusConflicting, "d-retracted": deals.StatusRetracted} {
		candidates = append(candidates, deals.NavigatorDeal{BusinessID: deals.BusinessID(name), BusinessName: name,
			Scope: deals.ScopeNationalFranchise, Category: deals.CategoryFoodDrink, Status: status, OfferSummary: "Free coffee"})
	}
	for include, want := range map[bool]string{false: "a-active", true: "a-active,b-unverified"} {
		var got []string
		for _, s := range ai.RankedStops(ai.ItineraryRequest{IncludeUnverified: include}, candidates) {
			got = append(got, s.BusinessName)
		}
		if strings.Join(got, ",") != want {
			t.Errorf("include unverified %v: got %v, want %s", include, got, want)
		}
	}
}
