package ai

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// A trip report explains one generated trip: what was loaded, what was not, and what the
// saved data shows. Code writes every sentence. A model may only choose which of them to
// highlight, so it cannot add a requirement, an hour, or a reason that was not saved.

// BuildStep is how one part of building the trip ended.
type BuildStep struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	State  string `json:"state"` // ok | warn | fail | skip
	Detail string `json:"detail"`
}

// ExclusionReason is why a saved offer was not considered.
type ExclusionReason string

const (
	ExcludedArea       ExclusionReason = "Saved for a different metro area"
	ExcludedStatus     ExclusionReason = "Marked retracted or conflicting"
	ExcludedUnverified ExclusionReason = "Unverified, and unverified offers were not included"
	ExcludedID         ExclusionReason = "Needs an ID you did not select"
	ExcludedCategory   ExclusionReason = "Outside your categories"
	ExcludedTooFar     ExclusionReason = "Local business too far from the start"
)

var exclusionOrder = []ExclusionReason{ExcludedArea, ExcludedStatus, ExcludedUnverified, ExcludedID, ExcludedCategory, ExcludedTooFar}

type Exclusion struct {
	Reason ExclusionReason `json:"reason"`
	Offers int             `json:"offers"`
}

// Funnel is how saved offers narrowed to the chosen stops.
type Funnel struct {
	SavedOffers int         `json:"saved_offers"`
	Excluded    []Exclusion `json:"excluded"`
	// Matched counts businesses, which can have several offers.
	Matched int `json:"matched_businesses"`
	// Located is nil when no starting point was used, so nothing was located.
	Located *int `json:"located_businesses"`
	Chosen  int  `json:"chosen"`
	// DidNotFit are better-ranked businesses left out because the times did not fit.
	DidNotFit []string `json:"did_not_fit"`
}

// StopCheck is what to confirm about one stop before going.
type StopCheck struct {
	Stop  int      `json:"stop"`
	Name  string   `json:"name"`
	Items []string `json:"items"`
}

// StopChecks lists each stop's gaps in the saved data.
func StopChecks(trip Itinerary) []StopCheck {
	checks := make([]StopCheck, 0, len(trip.Stops))
	for _, s := range trip.Stops {
		var items []string
		if s.IDRequired == deals.IDProofNoneStated {
			items = append(items, "No ID requirement is recorded. That does not mean none is needed.")
		}
		if trip.Start != nil {
			if s.OpeningHours == "" {
				items = append(items, "Opening hours are not recorded.")
			} else {
				items = append(items, "Listed hours are usual hours, not checked for November 11.")
			}
			if s.NameMatched {
				items = append(items, "Location was matched by name only. This branch is not confirmed to honor the offer.")
			}
		} else if s.Address == "" {
			items = append(items, "No location was planned for this stop.")
		}
		if s.HoursNote == "" {
			items = append(items, "No offer dates or hours are saved.")
		}
		if s.EvidenceURL == "" {
			items = append(items, "No source link is saved.")
		}
		checks = append(checks, StopCheck{Stop: s.Order, Name: s.BusinessName, Items: items})
	}
	return checks
}

// ReportFocus is what the person asked the highlights to be about.
type ReportFocus string

const (
	FocusChecks  ReportFocus = "checks"
	FocusHistory ReportFocus = "history"
	FocusWeather ReportFocus = "weather"
	FocusBuild   ReportFocus = "build"
)

// ParseReportFocus takes an empty value as things to check.
func ParseReportFocus(raw string) (ReportFocus, error) {
	switch f := ReportFocus(strings.TrimSpace(raw)); f {
	case "":
		return FocusChecks, nil
	case FocusChecks, FocusHistory, FocusWeather, FocusBuild:
		return f, nil
	}
	return "", fmt.Errorf("%w: unknown report focus", deals.ErrInvalidInput)
}

// MaxHighlights is how many statements a report highlights.
const MaxHighlights = 4

// Statement is a sentence the app can stand behind, offered for highlighting.
type Statement struct {
	ID    string      `json:"id"`
	Topic ReportFocus `json:"topic"`
	Text  string      `json:"text"`
}

// Highlights are the statements shown first.
type Highlights struct {
	Focus    ReportFocus `json:"focus"`
	Points   []string    `json:"points"`
	ChosenBy Provider    `json:"chosen_by"`
}

// HighlightChooser picks statement IDs for a focus, most useful first.
type HighlightChooser func(context.Context, ReportFocus, []Statement) ([]string, error)

// ReportStatements writes what can be said about a trip, each topic's most important first.
func ReportStatements(trip Itinerary) []Statement {
	var out []Statement
	add := func(topic ReportFocus, format string, args ...any) {
		out = append(out, Statement{ID: "s" + strconv.Itoa(len(out)+1), Topic: topic, Text: fmt.Sprintf(format, args...)})
	}
	total := len(trip.Stops)
	if total == 0 {
		return nil
	}
	named := func(match func(ItineraryStop) bool) (names []string) {
		for _, s := range trip.Stops {
			if match(s) {
				names = append(names, s.BusinessName)
			}
		}
		return names
	}
	gap := func(what string, match func(ItineraryStop) bool) {
		if names := named(match); len(names) > 0 {
			add(FocusChecks, "%s for %d of %d stops: %s.", what, len(names), total, strings.Join(names, ", "))
		}
	}

	add(FocusChecks, "No stop is confirmed to honor its offer on the trip date. Call ahead.")
	gap("No ID requirement is recorded (that does not mean none is needed)", func(s ItineraryStop) bool { return s.IDRequired == deals.IDProofNoneStated })
	if trip.Start != nil {
		gap("The location was matched by name only", func(s ItineraryStop) bool { return s.NameMatched })
		gap("Opening hours are not recorded", func(s ItineraryStop) bool { return s.OpeningHours == "" })
	}
	gap("No source link is saved", func(s ItineraryStop) bool { return s.EvidenceURL == "" })

	var repeat []string
	for _, s := range trip.Stops {
		if len(s.RecordedYears) > 1 {
			repeat = append(repeat, fmt.Sprintf("%s (%s)", s.BusinessName, joinYears(s.RecordedYears)))
		}
	}
	if len(repeat) > 0 {
		add(FocusHistory, "Active offers are saved for more than one year for %d of %d stops: %s. This does not show any offer was honored.", len(repeat), total, strings.Join(repeat, "; "))
		add(FocusHistory, "Compare each year's wording and source under Offer history. Different wording does not prove the terms changed.")
	}
	if names := named(func(s ItineraryStop) bool { return len(s.RecordedYears) == 1 }); len(names) > 0 {
		add(FocusHistory, "Only one year is saved for %s. Other years may simply not have been collected.", strings.Join(names, ", "))
	}

	if w := trip.Weather; w != nil && w.YearsSampled > 0 {
		add(FocusWeather, "Across %d sampled November 11s, the average high was %.0f°F and the average low %.0f°F. This is past weather, not a forecast.", w.YearsSampled, w.AvgHighF, w.AvgLowF)
		if len(w.Days) > 0 {
			low, high := w.Days[0], w.Days[0]
			wet, measured := 0, 0
			for _, d := range w.Days {
				if d.HighF < low.HighF {
					low = d
				}
				if d.HighF > high.HighF {
					high = d
				}
				if d.PrecipIn != nil {
					measured++
					if *d.PrecipIn >= deals.WetDayInches {
						wet++
					}
				}
			}
			add(FocusWeather, "Past November 11 highs ranged from %.0f°F in %d to %.0f°F in %d.", low.HighF, low.Year, high.HighF, high.Year)
			add(FocusWeather, "At least %.2f in of precipitation fell on %d of %d November 11s with a measurement.", deals.WetDayInches, wet, measured)
		}
		add(FocusWeather, "Weather did not change which stops were chosen or their order.")
	}

	f := trip.Funnel
	add(FocusBuild, "%d saved offers were loaded, %d businesses matched your conditions, and %d became stops.", f.SavedOffers, f.Matched, f.Chosen)
	if f.Located != nil {
		add(FocusBuild, "A nearby location was available for %d matching businesses. Only the best-ranked businesses are searched.", *f.Located)
	}
	if len(f.DidNotFit) > 0 {
		add(FocusBuild, "Left out because the times did not fit: %s.", strings.Join(f.DidNotFit, ", "))
	}
	add(FocusBuild, "Businesses are ranked by years saved in this app. Traffic, news, and closures were not checked.")
	return out
}

// ChooseHighlights is the choice made without a model: the focus topic first, then things
// to check.
func ChooseHighlights(focus ReportFocus, statements []Statement) []string {
	var ids []string
	for _, topic := range []ReportFocus{focus, FocusChecks} {
		for _, s := range statements {
			if s.Topic == topic && len(ids) < MaxHighlights && !slices.Contains(ids, s.ID) {
				ids = append(ids, s.ID)
			}
		}
	}
	return ids
}

// HighlightText returns the chosen statements' own text. Unknown and repeated IDs are
// dropped, so nothing a chooser returns can reach the page as text.
func HighlightText(ids []string, statements []Statement) []string {
	points := []string{}
	var used []string
	for _, id := range ids {
		for _, s := range statements {
			if s.ID == id && !slices.Contains(used, id) && len(points) < MaxHighlights {
				used = append(used, id)
				points = append(points, s.Text)
			}
		}
	}
	return points
}

func joinYears(years []int) string {
	text := make([]string, len(years))
	for i, y := range years {
		text[i] = strconv.Itoa(y)
	}
	if len(text) < 2 {
		return strings.Join(text, "")
	}
	return strings.Join(text[:len(text)-1], ", ") + " and " + text[len(text)-1]
}
