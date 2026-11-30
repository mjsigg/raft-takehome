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
		Metro:         deals.MetroSanAntonio,
		OnlyConfirmed: true,
		MaxStops:      5,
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
