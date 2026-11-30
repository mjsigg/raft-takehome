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

func (DeterministicEngine) PlanItinerary(_ context.Context, req ItineraryRequest, candidates []deals.NavigatorDeal) (Itinerary, error) {
	maxStops := req.MaxStops
	if maxStops <= 0 || maxStops > 8 {
		maxStops = 5
	}

	catFilter := make(map[deals.Category]struct{}, len(req.Categories))
	for _, c := range req.Categories {
		catFilter[c] = struct{}{}
	}

	filtered := make([]deals.NavigatorDeal, 0, len(candidates))
	for _, d := range candidates {
		if req.Metro != "" && d.Metro != req.Metro {
			continue
		}
		if d.Status == deals.StatusRetracted || d.Status == deals.StatusConflicting {
			continue
		}
		if req.OnlyConfirmed && d.Status != deals.StatusActive {
			continue
		}
		if req.ExcludeDD214 && d.IDRequired == deals.IDProofDD214 {
			continue
		}
		if len(catFilter) > 0 {
			if _, ok := catFilter[d.Category]; !ok {
				continue
			}
		}
		filtered = append(filtered, d)
	}

	windowRank := func(w deals.TimeWindow) int {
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

	sort.SliceStable(filtered, func(i, j int) bool {
		if req.PreferLocal && filtered[i].Scope != filtered[j].Scope {
			return filtered[i].Scope == deals.ScopeLocal
		}
		ri, rj := windowRank(filtered[i].TimeWindow), windowRank(filtered[j].TimeWindow)
		if ri != rj {
			return ri < rj
		}
		return filtered[i].BusinessName < filtered[j].BusinessName
	})

	seenBiz := make(map[deals.BusinessID]struct{})
	stops := make([]ItineraryStop, 0, maxStops)
	for _, d := range filtered {
		if _, dup := seenBiz[d.BusinessID]; dup {
			continue
		}
		seenBiz[d.BusinessID] = struct{}{}
		stops = append(stops, ItineraryStop{
			Order:        len(stops) + 1,
			TimeWindow:   d.TimeWindow,
			BusinessName: d.BusinessName,
			Category:     d.Category,
			OfferSummary: d.OfferSummary,
			Address:      d.Address,
			Coords:       d.Coords,
			IDRequired:   d.IDRequired,
			HoursNote:    d.HoursNote,
		})
		if len(stops) >= maxStops {
			break
		}
	}

	summary := fmt.Sprintf("Built a %d-stop Veterans Day route ordered by time window (morning -> evening).", len(stops))
	if len(stops) == 0 {
		summary = "No deals matched the selected constraints. Try relaxing filters."
	}

	return Itinerary{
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
