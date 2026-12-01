package ai

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// Travel time is an estimate from distance, not from roads or traffic. The factor and the
// speed are fixed assumptions.
const (
	roadDistanceFactor = 1.3
	assumedMPH         = 27.0
	// minimumVisit is how long before a closing time a visit still has to begin.
	minimumVisit       = 15
	defaultStartMinute = 9 * 60
	minutesPerDay      = 24 * 60
)

// timeWindow is a span in minutes after midnight. An end past midnight is more than a day.
type timeWindow struct{ from, to int }

func weekdayOf(d time.Weekday) *time.Weekday { return &d }

const clockPattern = `(?:noon|\d{1,2}(?::\d\d)?\s*(?:am|pm)?)`

var (
	rangePattern = regexp.MustCompile(`\b(open(?:ing)?|` + clockPattern + `)\s*(?:-|to|until)\s*(close|closing|` + clockPattern + `)(?:\W|$)`)
	untilPattern = regexp.MustCompile(`\b(?:until|til)\s+(` + clockPattern + `)(?:\W|$)`)
	// "November 11 until 4 p.m." must not read the day of the month as a start time.
	datePattern = regexp.MustCompile(`\b(?:nov(?:ember|\.)?)\s*\d{1,2}(?:st|nd|rd|th)?(?:\s*-\s*\d{1,2})?\b`)
	anyClock    = regexp.MustCompile(`\b(?:noon|\d{1,2}(?::\d\d)?\s*(?:am|pm))(?:\W|$)`)
)

// parseClock returns minutes after midnight. suffix is "" when the text has no am or pm.
func parseClock(text string) (minute int, suffix string, ok bool) {
	text = strings.TrimSpace(text)
	if text == "noon" {
		return 12 * 60, "pm", true
	}
	if strings.HasSuffix(text, "am") || strings.HasSuffix(text, "pm") {
		suffix, text = text[len(text)-2:], strings.TrimSpace(text[:len(text)-2])
	}
	hourText, minuteText, _ := strings.Cut(text, ":")
	hour, err := strconv.Atoi(hourText)
	if err != nil || hour < 1 || hour > 12 {
		return 0, "", false
	}
	mins := 0
	if minuteText != "" {
		if mins, err = strconv.Atoi(minuteText); err != nil || mins > 59 {
			return 0, "", false
		}
	}
	return withSuffix(hour*60+mins, suffix), suffix, true
}

func withSuffix(minute int, suffix string) int {
	if suffix == "" {
		return minute
	}
	minute %= 12 * 60
	if suffix == "pm" {
		minute += 12 * 60
	}
	return minute
}

// offerWindow reads the time limit stated by an offer. It answers only when the text states
// exactly one; two different limits, or a single start time, stay unknown.
func offerWindow(text string) (timeWindow, bool) {
	text = strings.ToLower(text)
	text = strings.NewReplacer("a.m.", "am", "p.m.", "pm", "–", "-", "—", "-").Replace(text)
	text = datePattern.ReplaceAllString(text, " on the day ")

	var found []timeWindow
	add := func(w timeWindow) {
		if !slices.Contains(found, w) {
			found = append(found, w)
		}
	}
	rest := text
	for _, m := range rangePattern.FindAllStringSubmatch(text, -1) {
		from, to := 0, minutesPerDay
		endSuffix := ""
		if !strings.HasPrefix(m[2], "clos") {
			minute, suffix, ok := parseClock(m[2])
			// "1 to 6" and "Nov. 10-11" are not times.
			if !ok || suffix == "" {
				continue
			}
			to, endSuffix = minute, suffix
		}
		if !strings.HasPrefix(m[1], "open") {
			minute, suffix, ok := parseClock(m[1])
			if !ok || (suffix == "" && endSuffix == "") {
				continue
			}
			if suffix == "" {
				// "3-6 pm" borrows pm. "11 to 3 pm" cannot, so it starts in the morning.
				if borrowed := withSuffix(minute, endSuffix); borrowed < to {
					minute = borrowed
				} else {
					minute = withSuffix(minute, "am")
				}
			}
			from = minute
		}
		if from < to {
			add(timeWindow{from, to})
			rest = strings.Replace(rest, m[0], " ", 1)
		}
	}
	for _, m := range untilPattern.FindAllStringSubmatch(rest, -1) {
		if minute, suffix, ok := parseClock(m[1]); ok && suffix != "" {
			add(timeWindow{0, minute})
			rest = strings.Replace(rest, m[0], " ", 1)
		}
	}
	// A time that was not part of the one window means there is more to it than we read.
	if len(found) != 1 || anyClock.MatchString(rest) {
		return timeWindow{}, false
	}
	return found[0], true
}

var osmDays = []string{"Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"}

var osmRule = regexp.MustCompile(`^(?:((?:(?:Mo|Tu|We|Th|Fr|Sa|Su)(?:-(?:Mo|Tu|We|Th|Fr|Sa|Su))?,?)+)\s+)?(off|closed|(?:\d\d:\d\d-\d\d:\d\d,?\s*)+)$`)

// openHours reads the common forms of OpenStreetMap's opening_hours for one weekday. Anything
// else, including holiday rules, is unknown. No intervals with ok means closed that day.
func openHours(spec string, day time.Weekday) (intervals []timeWindow, ok bool) {
	spec = strings.TrimSpace(spec)
	if spec == "24/7" {
		return []timeWindow{{0, minutesPerDay}}, true
	}
	if spec == "" {
		return nil, false
	}
	for _, rule := range strings.Split(spec, ";") {
		if rule = strings.TrimSpace(rule); rule == "" {
			continue
		}
		m := osmRule.FindStringSubmatch(rule)
		if m == nil {
			return nil, false
		}
		if m[1] != "" && !daysInclude(m[1], day) {
			continue
		}
		// A later rule for the same day replaces an earlier one.
		intervals = nil
		if m[2] == "off" || m[2] == "closed" {
			continue
		}
		for _, span := range strings.Split(strings.Trim(m[2], ", "), ",") {
			var fromH, fromM, toH, toM int
			if _, err := fmt.Sscanf(strings.TrimSpace(span), "%d:%d-%d:%d", &fromH, &fromM, &toH, &toM); err != nil {
				return nil, false
			}
			w := timeWindow{fromH*60 + fromM, toH*60 + toM}
			if w.to <= w.from {
				w.to += minutesPerDay
			}
			intervals = append(intervals, w)
		}
	}
	return intervals, true
}

func daysInclude(list string, day time.Weekday) bool {
	index := func(name string) int { return slices.Index(osmDays, name) }
	for _, part := range strings.Split(strings.Trim(list, ","), ",") {
		first, last, isRange := strings.Cut(part, "-")
		if !isRange {
			last = first
		}
		span := (index(last) - index(first) + 7) % 7
		if (int(day)-index(first)+7)%7 <= span {
			return true
		}
	}
	return false
}

// visit is a stop with the times of day it can be started.
type visit struct {
	stop       ItineraryStop
	allowed    []timeWindow
	knownOffer bool
	knownHours bool
}

// newVisit combines the offer's time limit with the branch's hours. Whatever is unknown does
// not restrict the stop, and the stop says so.
func newVisit(stop ItineraryStop, weekday *time.Weekday) visit {
	v := visit{stop: stop, allowed: []timeWindow{{0, minutesPerDay}}}
	offer, knownOffer := offerWindow(stop.HoursNote + ". " + stop.OfferSummary)
	if !knownOffer {
		// The same words can appear in both fields in a way that reads as two limits.
		offer, knownOffer = offerWindow(stop.OfferSummary)
	}
	var notes []string
	if knownOffer {
		v.knownOffer = true
		v.allowed = []timeWindow{offer}
		notes = append(notes, "offer "+windowText(offer))
	}
	if weekday != nil {
		if open, ok := openHours(stop.OpeningHours, *weekday); ok {
			v.knownHours = true
			var both []timeWindow
			for _, a := range v.allowed {
				for _, b := range open {
					if from, to := max(a.from, b.from), min(a.to, b.to); from < to {
						both = append(both, timeWindow{from, to})
					}
				}
			}
			v.allowed = both
			if len(open) == 0 {
				notes = append(notes, "closed on "+weekday.String()+"s")
			}
			for _, w := range open {
				notes = append(notes, "usually open "+windowText(w))
			}
		}
	}
	switch {
	case !v.knownOffer && !v.knownHours:
		v.stop.TimeNote = "Hours unknown, so the time is not verified."
	case !v.knownHours:
		v.stop.TimeNote = "Fits the " + strings.Join(notes, ", ") + ". Branch hours unknown."
	case !v.knownOffer:
		v.stop.TimeNote = "Fits: " + strings.Join(notes, ", ") + ". No offer time limit was read."
	default:
		v.stop.TimeNote = "Fits: " + strings.Join(notes, ", ") + "."
	}
	return v
}

func windowText(w timeWindow) string {
	switch {
	case w.from == 0 && w.to == minutesPerDay:
		return "all day"
	case w.from == 0:
		return "until " + ClockText(w.to)
	case w.to == minutesPerDay:
		return ClockText(w.from) + " to close"
	}
	return ClockText(w.from) + "–" + ClockText(w.to)
}

// ClockText writes minutes after midnight as a time of day.
func ClockText(minute int) string {
	return time.Date(2000, 1, 1, 0, minute%minutesPerDay, 0, 0, time.UTC).Format("3:04 PM")
}

func travelMinutes(from, to deals.Coords) int {
	return int(math.Ceil(deals.DistanceMiles(from, to) * roadDistanceFactor / assumedMPH * 60))
}

// begins is the earliest time a visit can start if the person arrives at arrive.
func (v visit) begins(arrive int) (int, bool) {
	best, found := 0, false
	for _, w := range v.allowed {
		at := max(arrive, w.from)
		if at+minimumVisit <= w.to && (!found || at < best) {
			best, found = at, true
		}
	}
	return best, found
}

// bestOrder tries every order and keeps the one that finishes first, then travels least. A trip
// has at most 8 stops, which is small enough to try them all. ok is false when no order fits.
func bestOrder(start deals.Coords, startMinute int, visits []visit) (best []ItineraryStop, ok bool) {
	bestFinish, bestTravel := math.MaxInt, math.MaxInt
	used := make([]bool, len(visits))
	order := make([]ItineraryStop, 0, len(visits))
	var try func(at deals.Coords, clock, travelled int)
	try = func(at deals.Coords, clock, travelled int) {
		if clock > bestFinish {
			return
		}
		if len(order) == len(visits) {
			if clock < bestFinish || travelled < bestTravel {
				bestFinish, bestTravel = clock, travelled
				best, ok = slices.Clone(order), true
			}
			return
		}
		for i, v := range visits {
			if used[i] {
				continue
			}
			travel := travelMinutes(at, v.stop.Coords)
			arrive := clock + travel
			begin, fits := v.begins(arrive)
			if !fits {
				continue
			}
			stop := v.stop
			stop.TravelMinutes, stop.ArriveMinute, stop.BeginMinute = travel, arrive, begin
			stop.WaitMinutes = begin - arrive
			stop.DwellMinutes = deals.DwellMinutes(stop.Category)
			stop.LegMiles = math.Round(deals.DistanceMiles(at, stop.Coords)*10) / 10
			used[i] = true
			order = append(order, stop)
			try(stop.Coords, begin+stop.DwellMinutes, travelled+travel)
			order = order[:len(order)-1]
			used[i] = false
		}
	}
	try(start, startMinute, 0)
	return best, ok
}

type schedule struct {
	stops      []ItineraryStop
	totalMiles float64
	didNotFit  []string // better-ranked businesses left out because of time
	known      int      // chosen stops with any known time limit
}

// scheduleStops takes stops best first and keeps each one that still leaves a workable day.
func scheduleStops(start deals.Coords, startMinute int, weekday *time.Weekday, ranked []ItineraryStop, maxStops int) schedule {
	var out schedule
	var chosen []visit
	for _, stop := range ranked {
		if len(chosen) == maxStops {
			break
		}
		v := newVisit(stop, weekday)
		order, ok := bestOrder(start, startMinute, append(slices.Clone(chosen), v))
		if !ok {
			out.didNotFit = append(out.didNotFit, stop.BusinessName)
			continue
		}
		chosen = append(chosen, v)
		out.stops = order
	}
	for _, v := range chosen {
		if v.knownOffer || v.knownHours {
			out.known++
		}
	}
	for _, s := range out.stops {
		out.totalMiles += s.LegMiles
	}
	out.totalMiles = math.Round(out.totalMiles*10) / 10
	return out
}
