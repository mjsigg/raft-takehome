package deals_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestParseBusiness(t *testing.T) {
	b, err := deals.ParseBusiness(deals.BusinessInput{
		ID:         "  Starbucks ",
		Name:       "Starbucks",
		Scope:      "national_franchise",
		Category:   "food_drink",
		WebsiteURL: "https://starbucks.com",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if b.ID != "starbucks" {
		t.Fatalf("got id %q, want %q", b.ID, "starbucks")
	}
	if b.Scope != deals.ScopeNationalFranchise {
		t.Fatalf("got scope %q, want %q", b.Scope, deals.ScopeNationalFranchise)
	}

	rawJSON, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if string(rawJSON) == "" {
		t.Fatalf("expected non-empty JSON")
	}

	if _, err := deals.ParseBusiness(deals.BusinessInput{
		ID:       "bad id!",
		Name:     "Bad",
		Scope:    "local",
		Category: "retail",
	}); err == nil {
		t.Fatalf("expected error for invalid business_id")
	}
	if _, err := deals.ParseBusiness(deals.BusinessInput{
		ID:       "target",
		Name:     "Target",
		Scope:    "national_franchise",
		Category: "unknown_cat",
	}); err == nil {
		t.Fatalf("expected error for invalid category")
	}
}

func TestParseLocation(t *testing.T) {
	loc, err := deals.ParseLocation(deals.LocationInput{
		BusinessID: "starbucks",
		Metro:      "San-Antonio",
		Address:    "123 Riverwalk",
		City:       "San Antonio",
		State:      "tx",
		Lat:        29.424,
		Lon:        -98.486,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loc.Metro != "san-antonio" || loc.State != "TX" {
		t.Fatalf("unexpected normalization: metro=%q state=%q", loc.Metro, loc.State)
	}

	if _, err := deals.ParseLocation(deals.LocationInput{
		BusinessID: "starbucks",
		Metro:      "san-antonio",
		Address:    "123 Riverwalk",
		City:       "San Antonio",
		State:      "Texas",
		Lat:        29.424,
		Lon:        -98.486,
	}); err == nil {
		t.Fatalf("expected error for 5-letter state")
	}
	if _, err := deals.ParseCoords(95.0, -98.0); err == nil {
		t.Fatalf("expected error for out-of-range latitude")
	}
}

func TestParseListing(t *testing.T) {
	l, err := deals.ParseListing(deals.ListingInput{
		BusinessID:   "target",
		Year:         2025,
		OfferSummary: "10% off entire purchase",
		TimeWindow:   "all_day",
		Fulfillment:  "either",
		IDRequired:   "military_id",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if l.Status != deals.StatusActive {
		t.Fatalf("expected default status active, got %q", l.Status)
	}
	if l.Year != 2025 {
		t.Fatalf("got year %d, want 2025", l.Year)
	}

	if _, err := deals.ParseListing(deals.ListingInput{
		BusinessID:   "target",
		Year:         1999,
		OfferSummary: "10% off",
		TimeWindow:   "all_day",
		Fulfillment:  "in_person",
		IDRequired:   "any_proof",
	}); err == nil {
		t.Fatalf("expected error for out-of-range year")
	}
}

func TestParseMetro(t *testing.T) {
	if len(deals.AllMetros()) != 3 {
		t.Fatalf("got %d metros, want 3", len(deals.AllMetros()))
	}
	m, err := deals.ParseMetro("  San-Antonio ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.ID != deals.MetroSanAntonio || m.State != "TX" {
		t.Fatalf("unexpected metro: %+v", m)
	}
	_, err = deals.ParseMetro("atlantis")
	if !errors.Is(err, deals.ErrUnsupportedMetro) {
		t.Fatalf("expected ErrUnsupportedMetro, got %v", err)
	}
}

func TestComputeReliability(t *testing.T) {
	confirmed := deals.ComputeReliability(deals.ReliabilityInput{
		CurrentYear:       2026,
		ActiveYears:       []int{2022, 2023, 2024, 2025, 2026},
		ConfirmedThisYear: true,
		DistinctSources:   3,
	})
	if confirmed.Grade != deals.GradeConfirmed || confirmed.Score != 100 || confirmed.Streak != 5 {
		t.Fatalf("unexpected confirmed result: %+v", confirmed)
	}

	likely := deals.ComputeReliability(deals.ReliabilityInput{
		CurrentYear:     2026,
		ActiveYears:     []int{2023, 2024, 2025},
		DistinctSources: 2,
	})
	if likely.Grade != deals.GradeLikely || likely.Streak != 3 {
		t.Fatalf("unexpected likely result: %+v", likely)
	}

	possible := deals.ComputeReliability(deals.ReliabilityInput{
		CurrentYear:     2026,
		ActiveYears:     []int{2024},
		DistinctSources: 1,
	})
	if possible.Grade != deals.GradePossible {
		t.Fatalf("unexpected possible result: %+v", possible)
	}

	conflicted := deals.ComputeReliability(deals.ReliabilityInput{
		CurrentYear:       2026,
		ActiveYears:       []int{2023, 2024, 2025},
		ConfirmedThisYear: true,
		DistinctSources:   2,
		HasConflict:       true,
	})
	if conflicted.Grade != deals.GradeUnsure {
		t.Fatalf("expected Unsure when HasConflict is true, got %+v", conflicted)
	}
}

func TestParseTriageInput(t *testing.T) {
	d, err := deals.ParseTriageInput(deals.TriageInput{
		DealListingID: "00000000-0000-0000-0000-000000000001",
		Action:        "approve",
		OverrideGrade: "confirmed",
		Note:          "Verified by phone",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.Reviewer != "operator" || d.OverrideGrade == nil || *d.OverrideGrade != deals.GradeConfirmed {
		t.Fatalf("unexpected parsed triage: %+v", d)
	}

	_, err = deals.ParseTriageInput(deals.TriageInput{
		DealListingID: "abc",
		Action:        "invalid_action",
	})
	if !errors.Is(err, deals.ErrInvalidTriage) {
		t.Fatalf("expected ErrInvalidTriage, got %v", err)
	}
}
