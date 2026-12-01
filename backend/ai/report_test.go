package ai_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestFunnelCountsEachExcludedOfferOnce(t *testing.T) {
	offer := func(name string, change func(*deals.NavigatorDeal)) deals.NavigatorDeal {
		d := deals.NavigatorDeal{BusinessName: name, Scope: deals.ScopeNationalFranchise, Category: deals.CategoryFoodDrink, Status: deals.StatusActive}
		change(&d)
		return d
	}
	plan, err := ai.DeterministicEngine{}.PlanItinerary(context.Background(), ai.ItineraryRequest{Categories: []deals.Category{deals.CategoryFoodDrink}}, []deals.NavigatorDeal{
		offer("kept", func(*deals.NavigatorDeal) {}),
		offer("kept", func(*deals.NavigatorDeal) {}),
		offer("unverified", func(d *deals.NavigatorDeal) { d.Status = deals.StatusUnverified }),
		offer("retracted", func(d *deals.NavigatorDeal) { d.Status = deals.StatusRetracted }),
		offer("retail", func(d *deals.NavigatorDeal) { d.Category = deals.CategoryRetail }),
	})
	if err != nil {
		t.Fatal(err)
	}
	f := plan.Funnel
	removed := 0
	for _, e := range f.Excluded {
		removed += e.Offers
	}
	if f.SavedOffers != 5 || f.Matched != 1 || f.Chosen != 1 || removed != 3 || f.Located != nil {
		t.Fatalf("%+v", f)
	}
}

func TestReportStatementsStateOnlyWhatIsSaved(t *testing.T) {
	wet, dry := 0.4, 0.0
	trip := ai.Itinerary{
		Stops: []ai.ItineraryStop{
			{Order: 1, BusinessName: "Alpha", IDRequired: deals.IDProofNoneStated, RecordedYears: []int{2021, 2026}},
			{Order: 2, BusinessName: "Beta", IDRequired: deals.IDProofMilitaryID, RecordedYears: []int{2026}},
		},
		Weather: &deals.HistoricalWeather{YearsSampled: 3, AvgHighF: 70, AvgLowF: 50, Days: []deals.WeatherDay{
			{Year: 2023, HighF: 60, PrecipIn: &wet}, {Year: 2024, HighF: 80, PrecipIn: &dry}, {Year: 2025, HighF: 70},
		}},
	}
	var all []string
	for _, s := range ai.ReportStatements(trip) {
		all = append(all, s.Text)
	}
	got := strings.Join(all, "\n")
	for _, want := range []string{"(that does not mean none is needed) for 1 of 2 stops: Alpha.", "for 1 of 2 stops: Alpha (2021 and 2026). This does not show any offer was honored.", "Only one year is saved for Beta",
		"60°F in 2023 to 80°F in 2024", "on 1 of 2 November 11s with a measurement", "not a forecast"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// Without a route, nothing is claimed about hours or matched locations.
	if strings.Contains(got, "Opening hours") || strings.Contains(got, "matched by name") {
		t.Errorf("claims about a route that was not planned:\n%s", got)
	}
	if len(ai.ReportStatements(ai.Itinerary{})) != 0 {
		t.Error("a trip with no stops has nothing to highlight")
	}
}

func TestChooseHighlightsPutsTheFocusFirst(t *testing.T) {
	statements := []ai.Statement{{ID: "a", Topic: ai.FocusChecks, Text: "check"}, {ID: "b", Topic: ai.FocusWeather, Text: "weather"}}
	got := ai.HighlightText(ai.ChooseHighlights(ai.FocusWeather, statements), statements)
	if len(got) != 2 || got[0] != "weather" || got[1] != "check" {
		t.Fatalf("%v", got)
	}
	if _, err := ai.ParseReportFocus("prices"); err == nil {
		t.Fatal("unknown focus must be refused")
	}
}
