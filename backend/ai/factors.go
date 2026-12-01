package ai

import (
	"fmt"
	"math"
	"strings"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// FactorUse says what part a factor played, so showing one never implies it shaped the plan.
type FactorUse string

const (
	FactorUsed       FactorUse = "used"        // it changed which stops were picked or their order
	FactorContext    FactorUse = "context"     // shown to help the person decide; the plan ignores it
	FactorNotChecked FactorUse = "not_checked" // no data was looked at
)

// PlanFactor is one thing a trip plan did or did not take into account.
type PlanFactor struct {
	Key    string    `json:"key"`
	Label  string    `json:"label"`
	Use    FactorUse `json:"use"`
	Detail string    `json:"detail"`
}

// planFactors states, from what the planner actually did, what went into a plan. Weather is
// added afterwards by AddWeather because it is fetched separately.
func planFactors(req ItineraryRequest, matched, placed, chosen int, timed schedule) []PlanFactor {
	ranking := "By years with an active listing saved in this app. Most businesses tie, and ties are alphabetical."
	statuses := "Only offers marked active were considered."
	if req.IncludeUnverified {
		statuses = "Active and unverified offers were considered."
	}
	found := fmt.Sprintf("%d businesses matched your conditions and %d were chosen. %s", matched, chosen, statuses)
	distance := PlanFactor{Key: "distance", Label: "Distance", Use: FactorNotChecked, Detail: "No starting point was given."}
	if req.Start != nil {
		found = fmt.Sprintf("%d businesses matched your conditions, %d had a location nearby, and %d were chosen. Only the best-ranked businesses are searched for. %s", matched, placed, chosen, statuses)
		ranking = "By years with an active listing saved in this app. Most businesses tie. Ties for which locations to search are alphabetical, then the nearer business is preferred."
		distance = PlanFactor{Key: "distance", Label: "Distance", Use: FactorUsed,
			Detail: "Straight lines, not roads. It breaks ties and feeds the travel time estimate."}
	}
	ids := PlanFactor{Key: "id", Label: "Your ID", Use: FactorContext, Detail: "None selected, so no offer was filtered out. Each stop shows its recorded requirement."}
	if len(req.HeldIDs) > 0 {
		ids = PlanFactor{Key: "id", Label: "Your ID", Use: FactorUsed, Detail: "Offers that need a different ID were removed."}
	}
	travel := PlanFactor{Key: "travel", Label: "Travel time", Use: FactorNotChecked, Detail: "No starting point was given."}
	hours := PlanFactor{Key: "hours", Label: "Opening hours and offer times", Use: FactorNotChecked, Detail: "No starting point was given, so no times were planned."}
	if req.Start != nil {
		travel = PlanFactor{Key: "travel", Label: "Travel time", Use: FactorUsed,
			Detail: fmt.Sprintf("Estimated as straight-line distance × %.1f at %.0f mph, plus an assumed time at each stop. Not road or traffic data.", roadDistanceFactor, assumedMPH)}
		detail := fmt.Sprintf("A time limit or usual hours could be read for %d of %d chosen stops. Unknown ones are not verified. Usual hours may differ on Veterans Day.", timed.known, chosen)
		if n := len(timed.didNotFit); n > 0 {
			detail += fmt.Sprintf(" Left out because the times did not fit: %s.", strings.Join(timed.didNotFit[:min(n, 5)], ", "))
			if n > 5 {
				detail += fmt.Sprintf(" And %d more.", n-5)
			}
		}
		use := FactorUsed
		if timed.known == 0 && len(timed.didNotFit) == 0 {
			use = FactorNotChecked
		}
		hours = PlanFactor{Key: "hours", Label: hours.Label, Use: use, Detail: detail}
	}
	if req.LocationsUnavailable != "" {
		tried := req.LocationsUnavailable + ", so "
		distance.Detail = tried + "distance was not used."
		travel.Detail = tried + "no travel time was estimated."
		hours.Detail = tried + "no visit times were planned."
	}
	// With no stops, nothing was measured, timed or ranked into a plan.
	if chosen == 0 && req.Start != nil {
		for _, f := range []*PlanFactor{&distance, &travel, &hours} {
			f.Use, f.Detail = FactorNotChecked, "No stops were chosen, so this did not affect the plan."
		}
	}
	return append([]PlanFactor{
		{Key: "deals", Label: "Saved deals", Use: FactorUsed, Detail: found},
		{Key: "ranking", Label: "Ranking", Use: FactorUsed, Detail: ranking},
		distance,
		ids,
		travel,
		hours,
	}, NotCheckedFactors()...)
}

// NotCheckedFactors are the things no plan looks at yet.
func NotCheckedFactors() []PlanFactor {
	return []PlanFactor{
		{Key: "traffic", Label: "Traffic", Use: FactorNotChecked,
			Detail: "No traffic data source is connected, so there are no volumes, recent or historical."},
		{Key: "news", Label: "News and closures", Use: FactorNotChecked,
			Detail: "No news, events or road closures were searched."},
	}
}

// AddWeather records what past November 11 weather looked like, or why it is missing.
func (it *Itinerary) AddWeather(weather *deals.HistoricalWeather, problem string) {
	factor := PlanFactor{Key: "weather", Label: "Past Nov 11 weather", Use: FactorNotChecked, Detail: "Not available: " + problem}
	if weather != nil {
		// The stored percentage is the share of sampled years that were wet.
		wet := int(math.Round(float64(weather.PrecipChancePct) * float64(weather.YearsSampled) / 100))
		factor.Use = FactorContext
		factor.Detail = fmt.Sprintf("Average high %.0f°F, low %.0f°F. At least 0.05 in of precipitation on %d of %d sampled November 11s. Source: Open-Meteo history, not a forecast. It did not change this plan.",
			weather.AvgHighF, weather.AvgLowF, wet, weather.YearsSampled)
	}
	it.Weather = weather
	// A new slice, so a copied plan does not change the one it came from.
	it.Factors = append(append([]PlanFactor(nil), it.Factors...), factor)
}
