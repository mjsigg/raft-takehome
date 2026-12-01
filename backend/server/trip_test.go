package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"github.com/mjsigg/raft-takehome/backend/ingest"
)

func TestBuildTripReportsWhatItDoesAsItHappens(t *testing.T) {
	candidates := []deals.NavigatorDeal{{ListingID: "l1", BusinessID: "cafe", BusinessName: "Cafe", Scope: deals.ScopeNationalFranchise,
		Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "Free coffee"}}
	var log []string
	deps := tripDeps{
		branches: func(context.Context, ai.ItineraryRequest, []deals.NavigatorDeal) (map[string]ai.StopPlace, error) {
			log = append(log, "searching")
			return map[string]ai.StopPlace{"Cafe": {Coords: deals.Coords{Lat: 29.43, Lon: -98.49}}}, nil
		},
		weather: func(context.Context, ai.ItineraryRequest) (deals.HistoricalWeather, error) {
			return deals.HistoricalWeather{AvgHighF: 70, YearsSampled: 5}, nil
		},
	}
	emit := func(s tripStep) { log = append(log, s.Key+":"+string(s.State)) }
	run := func() (ai.Itinerary, string, error) {
		log = nil
		plan, err := buildTrip(context.Background(), ai.ItineraryRequest{Start: &deals.Coords{Lat: 29.42, Lon: -98.49}}, candidates, deps, emit)
		return plan, strings.Join(log, " "), err
	}

	// ordered reports whether the steps appear in this order. Weather runs alongside them, so
	// its finish has no fixed place.
	ordered := func(log string, steps ...string) bool {
		rest := " " + log + " "
		for _, s := range steps {
			_, after, found := strings.Cut(rest, " "+s+" ")
			if !found {
				return false
			}
			rest = " " + after
		}
		return true
	}

	plan, got, err := run()
	// What is not checked is said up front. "running" precedes the work it describes.
	if err != nil || len(plan.Stops) != 1 || plan.Weather == nil || len(plan.Incomplete) != 0 ||
		!ordered(got, "deals:ok", "traffic:skip", "news:skip", "weather:running", "locations:running", "searching", "locations:ok", "route:ok", "travel:ok", "hours:skip", "highlights:skip") ||
		!ordered(got, "weather:running", "weather:ok") {
		t.Fatalf("err=%v stops=%d incomplete=%v\n got %s", err, len(plan.Stops), plan.Incomplete, got)
	}

	// Missing weather is reported and the trip is still built.
	deps.weather = func(context.Context, ai.ItineraryRequest) (deals.HistoricalWeather, error) {
		return deals.HistoricalWeather{}, errors.New("open-meteo returned HTTP 500")
	}
	plan, got, err = run()
	if err != nil || !ordered(got, "weather:warn") || !ordered(got, "highlights:skip") || plan.Weather != nil || len(plan.Incomplete) != 1 {
		t.Fatalf("err=%v incomplete=%v steps=%s", err, plan.Incomplete, got)
	}

	// A failed location lookup and a failed briefing still leave a trip, which says both were tried.
	deps.branches = func(context.Context, ai.ItineraryRequest, []deals.NavigatorDeal) (map[string]ai.StopPlace, error) {
		return nil, errors.New("search timed out")
	}
	deps.highlights = func(context.Context, ai.ReportFocus, []ai.Statement) ([]string, error) {
		return nil, errors.New("model unavailable")
	}
	plan, got, err = run()
	if err != nil || len(plan.Stops) != 1 || plan.Start != nil || len(plan.Incomplete) != 3 ||
		!ordered(got, "locations:fail", "route:ok", "highlights:fail") || !strings.Contains(plan.Summary, "Tried to look up nearby locations") {
		t.Fatalf("err=%v plan=%+v steps=%s", err, plan, got)
	}
	for _, f := range plan.Factors {
		if strings.Contains(f.Detail, "No starting point was given") || strings.Contains(f.Detail, "search timed out") {
			t.Fatalf("factor misstates the failure: %+v", f)
		}
	}
}

func TestBuildTripReadsWeatherWhileSearchingLocations(t *testing.T) {
	weatherStarted := make(chan struct{})
	deps := tripDeps{
		branches: func(context.Context, ai.ItineraryRequest, []deals.NavigatorDeal) (map[string]ai.StopPlace, error) {
			select {
			case <-weatherStarted:
				return nil, nil
			case <-time.After(2 * time.Second):
				t.Error("weather did not start while the location lookup was still running")
				return nil, nil
			}
		},
		weather: func(context.Context, ai.ItineraryRequest) (deals.HistoricalWeather, error) {
			close(weatherStarted)
			return deals.HistoricalWeather{YearsSampled: 5}, nil
		},
	}
	if _, err := buildTrip(context.Background(), ai.ItineraryRequest{Start: &deals.Coords{Lat: 29.42, Lon: -98.49}}, nil, deps, func(tripStep) {}); err != nil {
		t.Fatal(err)
	}
}

func TestTripIsRecordedInEvents(t *testing.T) {
	candidates := []deals.NavigatorDeal{{ListingID: "l1", BusinessID: "cafe", BusinessName: "Cafe", Scope: deals.ScopeNationalFranchise,
		Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "Free coffee"}}
	fail := false
	deps := tripDeps{
		branches: func(context.Context, ai.ItineraryRequest, []deals.NavigatorDeal) (map[string]ai.StopPlace, error) {
			if fail {
				return nil, errors.New("search timed out")
			}
			return map[string]ai.StopPlace{"Cafe": {Coords: deals.Coords{Lat: 29.43, Lon: -98.49}}}, nil
		},
		weather: func(context.Context, ai.ItineraryRequest) (deals.HistoricalWeather, error) {
			return deals.HistoricalWeather{YearsSampled: 5}, nil
		},
	}
	for _, want := range []EventStatus{EventOK, EventWarn} {
		fail = want == EventWarn
		events := newEventLog(5)
		_, _ = buildLoggedTrip(httptest.NewRequest("POST", "/api/ai/itinerary", nil), events,
			ai.ItineraryRequest{MaxStops: 3, Start: &deals.Coords{Lat: 29.42, Lon: -98.49}}, candidates, deps, func(tripStep) {})
		got := events.List()
		if len(got) != 1 || got[0].Kind != "trip" || got[0].Status != want {
			t.Fatalf("want one %s trip event, got %+v", want, got)
		}
		var stages []string
		for _, stage := range got[0].Stages {
			stages = append(stages, stage.Summary)
		}
		all := strings.Join(stages, "\n")
		if !strings.Contains(all, "Nearby locations: looking up") || strings.Contains(all, "Traffic") || strings.Contains(all, "search timed out") {
			t.Fatalf("unexpected stages:\n%s", all)
		}
	}
}

// Without a key nothing is searched, and the trip says so rather than claiming a failed try.
func TestTripWithoutALocationKey(t *testing.T) {
	start := deals.Coords{Lat: 29.42, Lon: -98.49}
	chain := deals.NavigatorDeal{BusinessID: "chain", BusinessName: "Chain", Scope: deals.ScopeNationalFranchise,
		Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "Free coffee"}
	shop := chain
	shop.BusinessID, shop.BusinessName, shop.Scope, shop.Coords = "shop", "Shop", deals.ScopeLocal, deals.Coords{Lat: 29.43, Lon: -98.49}
	nothingSaved := placeStore{saved: func(context.Context, deals.Coords, []string) (map[string]ingest.Branch, map[string]bool, error) {
		return nil, nil, nil
	}}
	deps := tripDeps{
		branches: func(ctx context.Context, req ai.ItineraryRequest, candidates []deals.NavigatorDeal) (map[string]ai.StopPlace, error) {
			return findStopBranches(ctx, req, candidates, nothingSaved, nil)
		},
		weather: func(context.Context, ai.ItineraryRequest) (deals.HistoricalWeather, error) {
			return deals.HistoricalWeather{YearsSampled: 5}, nil
		},
	}
	for name, tc := range map[string]struct {
		candidates []deals.NavigatorDeal
		wantStart  bool
		wantStops  int
	}{
		"a saved location still makes a route": {[]deals.NavigatorDeal{chain, shop}, true, 1},
		"nothing saved nearby":                 {[]deals.NavigatorDeal{chain}, false, 1},
	} {
		plan, err := buildTrip(context.Background(), ai.ItineraryRequest{Start: &start}, tc.candidates, deps, func(tripStep) {})
		if err != nil || (plan.Start != nil) != tc.wantStart || len(plan.Stops) != tc.wantStops || len(plan.Incomplete) != 1 {
			t.Fatalf("%s: err=%v plan=%+v", name, err, plan)
		}
		text := plan.Incomplete[0] + plan.Summary
		for _, f := range plan.Factors {
			text += f.Detail
		}
		if !strings.Contains(text, "no Geoapify key") || strings.Contains(text, "Tried to look up") {
			t.Errorf("%s: %s", name, text)
		}
	}
}

func TestTripReportKeepsStepsHistoryAndHighlights(t *testing.T) {
	candidates := []deals.NavigatorDeal{{ListingID: "l1", BusinessName: "Cafe", Scope: deals.ScopeNationalFranchise,
		Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "Free coffee", RecordedYears: []int{2021, 2026}}}
	deps := tripDeps{
		history: func(context.Context, []string) (map[string][]deals.PastOffer, error) {
			return map[string][]deals.PastOffer{"l1": {{Year: 2026, Offer: "Free coffee"}, {Year: 2021, Offer: "Free tea"}}}, nil
		},
		// A model's reply can name only statements the app wrote.
		highlights: func(_ context.Context, focus ai.ReportFocus, statements []ai.Statement) ([]string, error) {
			if focus != ai.FocusHistory {
				t.Errorf("focus %q", focus)
			}
			return []string{"no-such-id", "Bring your DD-214", statements[0].ID, statements[0].ID}, nil
		},
	}
	plan, err := buildTrip(context.Background(), ai.ItineraryRequest{ReportFocus: ai.FocusHistory}, candidates, deps, func(tripStep) {})
	if err != nil || len(plan.Stops[0].History) != 2 || len(plan.Checks) != 1 || plan.Funnel.Chosen != 1 || plan.Funnel.Located != nil {
		t.Fatalf("%v %+v", err, plan)
	}
	if len(plan.Highlights.Points) != 1 || plan.Highlights.ChosenBy != ai.ProviderClaude || strings.Contains(strings.Join(plan.Highlights.Points, " "), "DD-214") {
		t.Fatalf("highlights %+v", plan.Highlights)
	}
	keys := map[string]string{}
	for _, b := range plan.Build {
		if _, twice := keys[b.Key]; twice || b.State == "running" {
			t.Fatalf("build keeps one finished entry per step: %+v", plan.Build)
		}
		keys[b.Key] = b.State
	}
	if keys["history"] != "ok" || keys["highlights"] != "ok" || keys["traffic"] != "skip" {
		t.Fatalf("build %+v", plan.Build)
	}

	// Lost history and a reply with no usable IDs still leave a report, which says so.
	deps.history = func(context.Context, []string) (map[string][]deals.PastOffer, error) {
		return nil, errors.New("database detail")
	}
	deps.highlights = func(context.Context, ai.ReportFocus, []ai.Statement) ([]string, error) { return []string{"nope"}, nil }
	plan, err = buildTrip(context.Background(), ai.ItineraryRequest{}, candidates, deps, func(tripStep) {})
	if err != nil || len(plan.Incomplete) != 2 || plan.Highlights.ChosenBy != ai.ProviderDeterministic || len(plan.Highlights.Points) == 0 || strings.Contains(strings.Join(plan.Incomplete, " "), "database detail") {
		t.Fatalf("%v %+v", err, plan)
	}
}
