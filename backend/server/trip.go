package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"github.com/mjsigg/raft-takehome/backend/ingest"
)

type tripStepState string

const (
	stepRunning tripStepState = "running"
	stepOK      tripStepState = "ok"
	stepWarn    tripStepState = "warn"
	stepFail    tripStepState = "fail"
	stepSkip    tripStepState = "skip" // not checked at all
)

// tripStep is one thing the server is doing, or is not doing, while it builds a trip.
type tripStep struct {
	Key    string        `json:"key"`
	Label  string        `json:"label"`
	State  tripStepState `json:"state"`
	Detail string        `json:"detail"`
}

// tripDeps are the slow or outside parts of building a trip.
type tripDeps struct {
	locationCredit string
	// highlights is nil without a Claude key; the app then chooses.
	highlights ai.HighlightChooser
	// history is nil when there is no database to read.
	history  func(ctx context.Context, listingIDs []string) (map[string][]deals.PastOffer, error)
	branches func(ctx context.Context, req ai.ItineraryRequest, candidates []deals.NavigatorDeal) (map[string]ai.StopPlace, error)
	weather  func(context.Context, ai.ItineraryRequest) (deals.HistoricalWeather, error)
}

var errNoLocations = "Nearby locations: tried, but the location search did not return results. These stops may not be near you, and no route or times are planned."

var errSavedOnly = "Nearby locations: some location searches failed, so some nearby businesses may be missing."

// buildTrip reports each step as it happens. Every report comes from the work itself.
// Only the saved deals and the planner are required. A location lookup, weather, history or
// highlight choice that fails is reported, and the trip is built without it. Weather runs alongside the rest,
// because nothing else needs it.
func buildTrip(ctx context.Context, req ai.ItineraryRequest, candidates []deals.NavigatorDeal, deps tripDeps, emit func(tripStep)) (ai.Itinerary, error) {
	var emitting sync.Mutex
	var build []ai.BuildStep
	step := func(key, label string, state tripStepState, detail string) {
		emitting.Lock()
		defer emitting.Unlock()
		reported := tripStep{Key: key, Label: label, State: state, Detail: detail}
		// The report keeps how each step ended, in the order the steps first appeared.
		if i := slices.IndexFunc(build, func(b ai.BuildStep) bool { return b.Key == key }); i >= 0 {
			build[i] = ai.BuildStep{Key: key, Label: label, State: string(state), Detail: detail}
		} else {
			build = append(build, ai.BuildStep{Key: key, Label: label, State: string(state), Detail: detail})
		}
		emit(reported)
	}

	// 1. What there is to choose from, and what will not be looked at.
	step("deals", "Saved deals", stepOK, fmt.Sprintf("%d businesses match your conditions", len(ai.RankedStops(req, candidates))))
	for _, f := range ai.NotCheckedFactors() {
		step(f.Key, f.Label, stepSkip, f.Detail)
	}

	// 2. Past weather, for context only. It uses the requested start even if the lookup fails.
	var weather *deals.HistoricalWeather
	weatherProblem := "no starting point was given"
	var weatherWork sync.WaitGroup
	// Nothing may report after this function returns.
	defer weatherWork.Wait()
	if req.Start != nil {
		step("weather", "Past Nov 11 weather", stepRunning, "reading weather history")
		weatherWork.Add(1)
		go func(req ai.ItineraryRequest) {
			defer weatherWork.Done()
			found, err := deps.weather(ctx, req)
			if err != nil {
				slog.Warn("trip weather unavailable", "error", err)
				weatherProblem = "tried, but could not get weather history"
				step("weather", "Past Nov 11 weather", stepWarn, "Tried, but could not get weather history. The trip does not depend on it.")
				return
			}
			weather = &found
			step("weather", "Past Nov 11 weather", stepOK, found.Summary+" (for context only)")
		}(req)
	}

	// 3. Find somewhere to go
	var incomplete []string
	planReq := req
	if req.Start != nil {
		step("locations", "Nearby locations", stepRunning, "looking up locations for the best-ranked businesses")
		places, err := deps.branches(ctx, req, candidates)
		var partial *partialLookup
		switch {
		case ctx.Err() != nil:
			return ai.Itinerary{}, ctx.Err()
		case errors.As(err, &partial) && errors.Is(err, errNoLocationKey):
			planReq.Branches = places
			step("locations", "Nearby locations", stepWarn, "No Geoapify key is set, so only saved locations were used.")
			incomplete = append(incomplete, "Nearby locations: not searched, because no Geoapify key is set. Only saved locations were used.")
		case errors.Is(err, errNoLocationKey):
			step("locations", "Nearby locations", stepWarn, "No Geoapify key is set and no saved location is near the start. Continuing without locations.")
			incomplete = append(incomplete, "Nearby locations: not searched, because no Geoapify key is set. These stops may not be near you, and no route or times are planned.")
			planReq.Start, planReq.LocationsUnavailable = nil, "Nearby locations were not searched, because no Geoapify key is set"
		case errors.As(err, &partial):
			slog.Warn("trip branch search failed, using saved locations", "error", err)
			planReq.Branches = places
			step("locations", "Nearby locations", stepWarn, "Some location searches failed. Using the locations that were found or saved.")
			note := errSavedOnly
			var unfinished *ingest.IncompleteSearch
			if errors.As(err, &unfinished) {
				note = fmt.Sprintf("Nearby locations: %d location searches did not finish in time or failed, so some nearby businesses may be missing. Try again to search only those.", len(unfinished.Unanswered))
			}
			incomplete = append(incomplete, note)
		case err != nil:
			slog.Warn("trip branch search failed", "lat", req.Start.Lat, "lon", req.Start.Lon, "error", err)
			step("locations", "Nearby locations", stepFail, "Tried, but the location search did not return results. Continuing without locations.")
			incomplete = append(incomplete, errNoLocations)
			planReq.Start, planReq.LocationsUnavailable = nil, "Tried to look up nearby locations, but could not"
		default:
			planReq.Branches = places
			step("locations", "Nearby locations", stepOK, fmt.Sprintf("found %d nearby, matched by name", len(places)))
		}
	}

	// 4. Pick and order the stops. This is quick and uses no model.
	route, err := ai.DeterministicEngine{}.PlanItinerary(ctx, planReq, candidates)
	if err != nil {
		return ai.Itinerary{}, err
	}
	state, detail := stepOK, fmt.Sprintf("%d stops chosen", len(route.Stops))
	if planReq.Start != nil {
		detail += fmt.Sprintf(", %.1f straight-line miles", route.TotalMiles)
	}
	if len(route.Stops) == 0 {
		state = stepWarn
	}
	step("route", "Choose and order stops", state, detail)
	// What the route actually did with travel time and hours.
	for _, f := range route.Factors {
		if f.Key == "travel" || f.Key == "hours" {
			used := stepOK
			if f.Use == ai.FactorNotChecked {
				used = stepSkip
			}
			step(f.Key, f.Label, used, f.Detail)
		}
	}

	// 5. Each stop's saved offers by year
	weatherWork.Wait()
	plan := route
	if deps.history != nil && len(plan.Stops) > 0 {
		step("history", "Offer history", stepRunning, "reading saved offers for each stop")
		ids := make([]string, len(plan.Stops))
		for i, s := range plan.Stops {
			ids[i] = s.ListingID
		}
		found, err := deps.history(ctx, ids)
		switch {
		case ctx.Err() != nil:
			return ai.Itinerary{}, ctx.Err()
		case err != nil:
			slog.Warn("trip history unavailable", "error", err)
			step("history", "Offer history", stepFail, "Tried, but could not read saved offers by year. The stops are not affected.")
			incomplete = append(incomplete, "Offer history: tried, but could not read it. It does not affect the stops.")
		default:
			// A new slice, so the planner's own stops are not changed.
			plan.Stops = slices.Clone(plan.Stops)
			records := 0
			for i := range plan.Stops {
				plan.Stops[i].History = found[plan.Stops[i].ListingID]
				records += len(plan.Stops[i].History)
			}
			step("history", "Offer history", stepOK, fmt.Sprintf("loaded %d saved offer records for %d stops", records, len(plan.Stops)))
		}
	}

	if req.Start != nil && weather == nil {
		incomplete = append(incomplete, "Past weather: tried, but could not get it. It does not affect the stops.")
	}
	plan.AddWeather(weather, weatherProblem)
	plan.Incomplete = incomplete
	if planReq.Start != nil {
		plan.LocationCredit = deps.locationCredit
	}
	plan.Checks = ai.StopChecks(plan)

	// 6. Choose what the report shows first, from sentences the app wrote
	statements := ai.ReportStatements(plan)
	focus := req.ReportFocus
	if focus == "" {
		focus = ai.FocusChecks
	}
	plan.Highlights = ai.Highlights{Focus: focus, ChosenBy: ai.ProviderDeterministic,
		Points: ai.HighlightText(ai.ChooseHighlights(focus, statements), statements)}
	switch {
	case len(statements) == 0:
		step("highlights", "Report highlights", stepSkip, "There are no stops to highlight.")
	case deps.highlights == nil:
		step("highlights", "Report highlights", stepSkip, "No Claude key is set, so the app chose the highlights. No AI was used.")
	default:
		step("highlights", "Report highlights", stepRunning, "AI is choosing which facts to show first")
		ids, err := deps.highlights(ctx, focus, statements)
		points := ai.HighlightText(ids, statements)
		switch {
		case ctx.Err() != nil:
			return ai.Itinerary{}, ctx.Err()
		case err != nil || len(points) == 0:
			slog.Warn("trip highlights unavailable", "error", err)
			step("highlights", "Report highlights", stepFail, "Tried, but AI could not choose the highlights. The app chose them.")
			plan.Incomplete = append(plan.Incomplete, "AI highlights: tried, but it failed. The app chose the highlights.")
		default:
			plan.Highlights.Points, plan.Highlights.ChosenBy = points, ai.ProviderClaude
			step("highlights", "Report highlights", stepOK, "AI chose from facts the app wrote")
		}
	}
	emitting.Lock()
	defer emitting.Unlock()
	plan.Build = slices.Clone(build)
	return plan, nil
}

// buildLoggedTrip builds a trip and records it in Events: each step as it happens, including
// retries, then the outcome. Steps that were not checked are left out.
func buildLoggedTrip(r *http.Request, events *eventLog, req ai.ItineraryRequest, candidates []deals.NavigatorDeal, deps tripDeps, emit func(tripStep)) (ai.Itinerary, error) {
	label := "Plan trip"
	if req.MaxStops > 0 {
		label = fmt.Sprintf("Plan trip: up to %d stops", req.MaxStops)
	}
	id := events.Start(r, "trip", label, "starting", nil)
	states := map[tripStepState]EventStatus{stepRunning: EventRunning, stepOK: EventOK, stepWarn: EventWarn, stepFail: EventError}
	plan, err := buildTrip(r.Context(), req, candidates, deps, func(s tripStep) {
		if status, ok := states[s.State]; ok {
			events.AddStage(id, s.Key, status, s.Label+": "+s.Detail)
		}
		emit(s)
	})
	switch {
	case err != nil:
		events.Finish(id, EventError, err.Error())
	case len(plan.Incomplete) > 0:
		events.Finish(id, EventWarn, fmt.Sprintf("%d stops planned. %s", len(plan.Stops), strings.Join(plan.Incomplete, " ")))
	case len(plan.Stops) == 0:
		events.Finish(id, EventWarn, "no stops matched")
	default:
		events.Finish(id, EventOK, fmt.Sprintf("%d stops planned", len(plan.Stops)))
	}
	return plan, err
}

// nextVeteransDay is the November 11 a trip planned now would be for.
func nextVeteransDay(now time.Time) time.Time {
	day := time.Date(now.Year(), time.November, 11, 0, 0, 0, 0, time.UTC)
	if now.After(day.AddDate(0, 0, 1)) {
		return day.AddDate(1, 0, 0)
	}
	return day
}
