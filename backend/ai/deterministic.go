package ai

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// DeterministicEngine implements Grader and Planner using explicit local rules
// when no remote AI API keys are configured.
type DeterministicEngine struct{}

func (DeterministicEngine) Grade(_ context.Context, snap GradeSnapshot) (Judgment, error) {
	rel := deals.ComputeReliability(deals.ReliabilityInput{
		CurrentYear:       int(snap.Year),
		ActiveYears:       snap.ActiveYears,
		ConfirmedThisYear: snap.Status == deals.StatusActive,
		DistinctSources:   snap.DistinctSources,
		HasConflict:       snap.Status == deals.StatusConflicting,
	})

	confidence := float64(rel.Score) / 100.0
	if snap.Status == deals.StatusUnverified {
		confidence = 0.52
	}
	if snap.Status == deals.StatusConflicting {
		confidence = 0.38
	}

	legitProb := confidence
	if snap.Scope == deals.ScopeNationalFranchise && legitProb < 0.85 && snap.Status == deals.StatusActive {
		legitProb = 0.90
	}

	corrScore := snap.DistinctSources + 1
	if corrScore < 1 {
		corrScore = 1
	}
	if corrScore > 5 {
		corrScore = 5
	}

	rationale := fmt.Sprintf(
		"Deterministic rubric: %d active years (%d-yr streak), %d corroborating source(s), status=%s -> %s (%d/100).",
		rel.YearsCount, rel.Streak, snap.DistinctSources, snap.Status, rel.Grade, rel.Score,
	)

	return Judgment{
		DealListingID:      snap.ListingID,
		Provider:           ProviderDeterministic,
		ModelName:          "reliability-rubric-v1",
		PredictedGrade:     rel.Grade,
		Confidence:         confidence,
		IsLegitimateProb:   legitProb,
		CorroborationScore: corrScore,
		Rationale:          rationale,
		CreatedAt:          time.Now().UTC(),
	}, nil
}

// RankedStops returns every offer that meets the conditions, best first, one per business.
func RankedStops(req ItineraryRequest, candidates []deals.NavigatorDeal) []ItineraryStop {
	ranked, _ := rankStops(req, candidates)
	return ranked
}

// rankStops also says how many offers each condition removed. An offer is counted once,
// under the first condition that removed it.
func rankStops(req ItineraryRequest, candidates []deals.NavigatorDeal) ([]ItineraryStop, []Exclusion) {
	excluded := map[ExclusionReason]int{}
	catFilter := make(map[deals.Category]struct{}, len(req.Categories))
	for _, c := range req.Categories {
		catFilter[c] = struct{}{}
	}
	held := make(map[deals.IDProof]bool, len(req.HeldIDs))
	for _, id := range req.HeldIDs {
		held[id] = true
	}

	filtered := make([]ItineraryStop, 0, len(candidates))
	local := make(map[string]bool, len(candidates))
	for _, d := range candidates {
		// Chain offers have no metro, so a metro filter keeps them.
		if req.Metro != "" && d.Metro != req.Metro && !(d.Metro == "" && d.Scope == deals.ScopeNationalFranchise) {
			excluded[ExcludedArea]++
			continue
		}
		if d.Status == deals.StatusRetracted || d.Status == deals.StatusConflicting {
			excluded[ExcludedStatus]++
			continue
		}
		if !req.IncludeUnverified && d.Status != deals.StatusActive {
			excluded[ExcludedUnverified]++
			continue
		}
		if req.ExcludeDD214 && d.IDRequired == deals.IDProofDD214 {
			excluded[ExcludedID]++
			continue
		}
		// "any proof" and "none stated" never rule an offer out.
		if len(held) > 0 && d.IDRequired != deals.IDProofAnyProof && d.IDRequired != deals.IDProofNoneStated && !held[d.IDRequired] {
			excluded[ExcludedID]++
			continue
		}
		if len(catFilter) > 0 {
			if _, ok := catFilter[d.Category]; !ok {
				excluded[ExcludedCategory]++
				continue
			}
		}
		// A saved location far from the start is no use. A local business is then too far; a
		// chain may have a branch nearer, so it is looked up instead.
		if req.Start != nil && d.Coords != (deals.Coords{}) && deals.DistanceMiles(*req.Start, d.Coords)*1609.344 > NearbyMeters {
			if d.Scope == deals.ScopeLocal {
				excluded[ExcludedTooFar]++
				continue
			}
			d.Coords, d.Address = deals.Coords{}, ""
		}
		local[d.BusinessName] = d.Scope == deals.ScopeLocal
		filtered = append(filtered, ItineraryStop{
			ListingID:    d.ListingID,
			EvidenceURL:  d.EvidenceURL,
			SourceName:   d.SourceName,
			TimeWindow:   d.TimeWindow,
			BusinessName: d.BusinessName,
			Category:     d.Category,
			OfferSummary: d.OfferSummary,
			Address:      d.Address,
			Coords:       d.Coords,
			IDRequired:   d.IDRequired,
			HoursNote:    d.HoursNote,

			RecordedYears:   d.RecordedYears,
			HistoryStrength: d.HistoryStrength,
		})
	}

	// Years on record picks the stops. Name breaks ties so a repeat gives the same plan.
	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if req.PreferLocal && local[a.BusinessName] != local[b.BusinessName] {
			return local[a.BusinessName]
		}
		if len(a.RecordedYears) != len(b.RecordedYears) {
			return len(a.RecordedYears) > len(b.RecordedYears)
		}
		return a.BusinessName < b.BusinessName
	})

	// One stop per business, even when it has several offers or branches.
	seen := make(map[string]int)
	ranked := make([]ItineraryStop, 0, len(filtered))
	for _, stop := range filtered {
		if i, ok := seen[stop.BusinessName]; ok {
			// A row with a location beats one without, so it is not searched for again.
			if ranked[i].Coords == (deals.Coords{}) && stop.Coords != (deals.Coords{}) {
				ranked[i] = stop
			}
			continue
		}
		seen[stop.BusinessName] = len(ranked)
		ranked = append(ranked, stop)
	}
	reasons := []Exclusion{}
	for _, reason := range exclusionOrder {
		if n := excluded[reason]; n > 0 {
			reasons = append(reasons, Exclusion{Reason: reason, Offers: n})
		}
	}
	return ranked, reasons
}

func windowRank(w deals.TimeWindow) int {
	switch w {
	case deals.TimeWindowMorning:
		return 1
	case deals.TimeWindowMidday:
		return 2
	case deals.TimeWindowAllDay:
		return 3
	case deals.TimeWindowEvening:
		return 4
	default:
		return 5
	}
}

// placeStops keeps the stops that have somewhere to go: a confirmed location or a nearby branch.
func placeStops(ranked []ItineraryStop, branches map[string]StopPlace) []ItineraryStop {
	placed := make([]ItineraryStop, 0, len(ranked))
	// Two listing names can match one building, which is still one stop. The better ranked one stays.
	taken := make(map[deals.Coords]bool, len(ranked))
	for _, stop := range ranked {
		if stop.Coords == (deals.Coords{}) {
			branch, ok := branches[stop.BusinessName]
			if !ok {
				continue
			}
			stop.Coords, stop.Address, stop.NameMatched = branch.Coords, branch.Address, true
			stop.OpeningHours, stop.LocationFoundOn = branch.OpeningHours, branch.FoundOn
		}
		if taken[stop.Coords] {
			continue
		}
		taken[stop.Coords] = true
		placed = append(placed, stop)
	}
	return placed
}

// preferNearer breaks ties in years on record by distance from the start. Most businesses have
// the same history, and without this their names would decide which of them are visited.
func preferNearer(start deals.Coords, stops []ItineraryStop) {
	sort.SliceStable(stops, func(i, j int) bool {
		a, b := stops[i], stops[j]
		if len(a.RecordedYears) != len(b.RecordedYears) {
			return len(a.RecordedYears) > len(b.RecordedYears)
		}
		return deals.DistanceMiles(start, a.Coords) < deals.DistanceMiles(start, b.Coords)
	})
}

func (DeterministicEngine) PlanItinerary(_ context.Context, req ItineraryRequest, candidates []deals.NavigatorDeal) (Itinerary, error) {
	maxStops := req.MaxStops
	if maxStops <= 0 || maxStops > 8 {
		maxStops = 5
	}

	stops, excluded := rankStops(req, candidates)
	matched := len(stops)
	if req.Start != nil {
		stops = placeStops(stops, req.Branches)
		preferNearer(*req.Start, stops)
	}
	placed := len(stops)

	ranked := "years on record"
	var total float64
	var summary string
	var timed schedule
	if req.Start != nil {
		startMinute := defaultStartMinute
		if req.StartMinute != nil {
			startMinute = *req.StartMinute
		}
		timed = scheduleStops(*req.Start, startMinute, req.Weekday, stops, maxStops)
		stops, total = timed.stops, timed.totalMiles
		summary = fmt.Sprintf("Picked %d of up to %d stops with a nearby location, by %s. They are ordered to fit known time limits and finish early, using estimated travel time (%.1f straight-line miles).", len(stops), maxStops, ranked, total)
	} else {
		if len(stops) > maxStops {
			stops = stops[:maxStops]
		}
		sort.SliceStable(stops, func(i, j int) bool { return windowRank(stops[i].TimeWindow) < windowRank(stops[j].TimeWindow) })
		summary = fmt.Sprintf("Picked %d Veterans Day stops by %s. Distance is not considered.", len(stops), ranked)
	}
	for i := range stops {
		stops[i].Order = i + 1
	}
	if req.LocationsUnavailable != "" {
		summary = fmt.Sprintf("%s. Picked %d saved deals by %s. They may not be near you, and no route or times are planned.", req.LocationsUnavailable, len(stops), ranked)
	}
	if len(stops) == 0 {
		switch {
		case matched == 0:
			summary = "No deals matched the selected constraints. Try relaxing filters."
		case req.Start != nil && placed == 0:
			summary = fmt.Sprintf("No stops: %d businesses matched your conditions, but no location for the ones searched was found within about 15 miles of the start. Try starting nearer a city.", matched)
		default:
			summary = "No stops fit the times from this start. Try an earlier start time or different conditions."
		}
		// An empty list, not null: the screen loops over it.
		stops = []ItineraryStop{}
	}

	funnel := Funnel{SavedOffers: len(candidates), Excluded: excluded, Matched: matched, Chosen: len(stops), DidNotFit: []string{}}
	if req.Start != nil {
		funnel.Located = &placed
		funnel.DidNotFit = append(funnel.DidNotFit, timed.didNotFit...)
	}

	return Itinerary{
		Funnel:        funnel,
		Factors:       planFactors(req, matched, placed, len(stops), timed),
		Start:         req.Start,
		TotalMiles:    total,
		Metro:         req.Metro,
		Provider:      ProviderDeterministic,
		ModelName:     "route-planner-v1",
		Summary:       summary,
		Stops:         stops,
		GoogleMapsURL: BuildGoogleMapsURL(stops),
		GeneratedAt:   time.Now().UTC(),
	}, nil
}

// CheckSourceRelevance applies a transparent local keyword heuristic when Jev is not configured.
func (DeterministicEngine) CheckSourceRelevance(_ context.Context, pageURL, pageText string) (SourceGateResult, error) {
	combined := strings.ToLower(pageURL + " " + pageText)

	audienceHits := 0
	for _, term := range []string{"veteran", "military", "active duty", "active-duty", "service member", "armed forces"} {
		if strings.Contains(combined, term) {
			audienceHits++
		}
	}
	offerHits := 0
	for _, term := range []string{"discount", "free ", "complimentary", "deal", "offer", "admission", "meal", "appreciation"} {
		if strings.Contains(combined, term) {
			offerHits++
		}
	}

	if audienceHits == 0 || offerHits == 0 {
		return SourceGateResult{
			Relevant:   false,
			Confidence: 0.15,
			Kind:       "unrelated",
			Provider:   ProviderDeterministic,
			Rationale:  "Deterministic gate: page text did not contain both veteran/military and offer/discount signals.",
		}, nil
	}

	kind := "single_venue"
	if strings.Contains(combined, "discounts") || strings.Contains(combined, "offers") || strings.Contains(combined, "participating") {
		kind = "roundup"
	}
	confidence := 0.72
	if audienceHits >= 2 && offerHits >= 2 {
		confidence = 0.88
	}
	return SourceGateResult{
		Relevant:   true,
		Confidence: confidence,
		Kind:       kind,
		Provider:   ProviderDeterministic,
		Rationale:  fmt.Sprintf("Deterministic gate: matched %d military + %d offer signal(s) -> %s.", audienceHits, offerHits, kind),
	}, nil
}
