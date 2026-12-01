package ai

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// The phrasings come from saved offers. "" means the text must stay unknown.
func TestOfferWindow(t *testing.T) {
	for text, want := range map[string]string{
		"on November 11, from 4 p.m. to close":                          "960-1440",
		"Military Appreciation Night on November 11, from 5pm to close": "1020-1440",
		"Veterans eat for free 5 p.m.-closing Nov. 11":                  "1020-1440",
		"On November 11, from open until 4 p.m.":                        "0-960",
		"lunch with any entrée purchase, opening to 4 p.m.":             "0-960",
		"for veterans on November 11 until 4 p.m.":                      "0-960",
		"dine-in until 11:00 a.m.":                                      "0-660",
		"from 11am to 3pm":                                              "660-900",
		"11am-3pm on November 11":                                       "660-900",
		"from 12:00pm-3:00pm":                                           "720-900",
		"from 6 to 10 a.m.; 15% off groceries":                          "360-600",
		"meal for all veterans from 3-6 p.m. on Thursday":               "900-1080",
		"breakfast from 5 a.m. until noon":                              "300-720",
		"Lunch from 11 to 3 p.m.":                                       "660-900",
		"Complimentary lunch from 11 AM to 4 PM using a code":           "660-960",
		// Not a window we can be sure of.
		"Free concert at 1 p.m. on the plaza":                "",
		"Kohl's runs Nov. 10-11":                             "",
		"Castle Combo 1 to 6 for veterans":                   "",
		"Lunch 11 a.m. to 2 p.m. or dinner 5 p.m. to 8 p.m.": "",
		"Free coffee on November 11":                         "",
	} {
		got := ""
		if w, ok := offerWindow(text); ok {
			got = fmt.Sprintf("%d-%d", w.from, w.to)
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestOpenHours(t *testing.T) {
	for _, tc := range []struct {
		spec string
		day  time.Weekday
		want string // "unknown", "closed", or intervals
	}{
		{"Su-Th 11:00-23:00; Fr-Sa 11:00-23:45", time.Thursday, "[{660 1380}]"},
		{"Su-Th 11:00-23:00; Fr-Sa 11:00-23:45", time.Friday, "[{660 1425}]"},
		{"Mo-Fr 11:00-14:00,17:00-21:00", time.Wednesday, "[{660 840} {1020 1260}]"},
		{"Mo-Su 06:00-22:00; Th off", time.Thursday, "closed"},
		{"Sa,Su 10:00-18:00", time.Thursday, "closed"},
		{"10:00-02:00", time.Thursday, "[{600 1560}]"},
		{"24/7", time.Thursday, "[{0 1440}]"},
		// A holiday rule or anything unfamiliar could change Veterans Day, so it is not guessed.
		{"Mo-Su 09:00-17:00; PH off", time.Thursday, "unknown"},
		{"Nov-Mar: Mo-Su 10:00-16:00", time.Thursday, "unknown"},
		{"sunrise-sunset", time.Thursday, "unknown"},
		{"", time.Thursday, "unknown"},
	} {
		intervals, ok := openHours(tc.spec, tc.day)
		got := "unknown"
		if ok && len(intervals) == 0 {
			got = "closed"
		} else if ok {
			got = fmt.Sprint(intervals)
		}
		if got != tc.want {
			t.Errorf("%q on %s: got %s, want %s", tc.spec, tc.day, got, tc.want)
		}
	}
}

func TestPlanSchedulesAroundHoursAndTravel(t *testing.T) {
	deal := func(name, offer string) deals.NavigatorDeal {
		return deals.NavigatorDeal{BusinessID: deals.BusinessID(name), BusinessName: name, Scope: deals.ScopeNationalFranchise,
			Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: offer}
	}
	at := func(lat float64) deals.Coords { return deals.Coords{Lat: lat, Lon: -98.49} }
	plan := func(startMinute int) Itinerary {
		got, err := DeterministicEngine{}.PlanItinerary(context.Background(), ItineraryRequest{
			Start: &deals.Coords{Lat: 29.42, Lon: -98.49}, StartMinute: &startMinute, Weekday: weekdayOf(time.Thursday),
			Branches: map[string]StopPlace{
				"dinner":  {Coords: at(29.43)}, // closest, but only in the evening
				"anytime": {Coords: at(29.48)},
				"lunch":   {Coords: at(29.50)},
				"closed":  {Coords: at(29.44), OpeningHours: "Mo-We 09:00-17:00"},
			},
		}, []deals.NavigatorDeal{deal("dinner", "$40 off from 5pm to close"), deal("anytime", "$5 off"),
			deal("lunch", "$5 off from 11 a.m. to 2 p.m."), deal("closed", "$30 off")})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return got
	}
	names := func(it Itinerary) string {
		var out []string
		for _, s := range it.Stops {
			out = append(out, s.BusinessName)
		}
		return strings.Join(out, ",")
	}

	morning := plan(10 * 60)
	if got := names(morning); got != "anytime,lunch,dinner" {
		t.Fatalf("order = %s, want anytime,lunch,dinner (closed on Thursday left out)", got)
	}
	for _, s := range morning.Stops {
		if s.BusinessName == "dinner" && (s.BeginMinute < 17*60 || s.WaitMinutes <= 0) {
			t.Errorf("dinner begins at %d after waiting %d", s.BeginMinute, s.WaitMinutes)
		}
		if s.BusinessName == "lunch" && (s.BeginMinute < 11*60 || s.BeginMinute >= 14*60) {
			t.Errorf("lunch begins outside its window: %d", s.BeginMinute)
		}
		if s.TravelMinutes <= 0 || s.DwellMinutes <= 0 || s.ArriveMinute <= 10*60 {
			t.Errorf("%s has no time estimate: %+v", s.BusinessName, s)
		}
	}
	// Starting after lunch ends, the lunch offer cannot be used at all.
	if got := names(plan(15 * 60)); got != "anytime,dinner" {
		t.Errorf("afternoon order = %s, want anytime,dinner", got)
	}
}
