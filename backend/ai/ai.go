package ai

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

var (
	ErrRateLimited         = errors.New("ai provider rate limited")
	ErrProviderUnavailable = errors.New("ai provider unavailable")
	ErrInvalidResponse     = errors.New("ai provider invalid response")
)

func providerStatusError(provider string, status int) error {
	if status == 429 {
		return fmt.Errorf("%s returned HTTP %d: %w", provider, status, ErrRateLimited)
	}
	return fmt.Errorf("%s returned HTTP %d: %w", provider, status, ErrProviderUnavailable)
}

type Provider string

const (
	ProviderJev           Provider = "jev"
	ProviderClaude        Provider = "claude"
	ProviderDeterministic Provider = "deterministic"
)

// Small consumer interfaces for Grader and Planner.
// Mode is chosen explicitly at startup in NewService — no silent fallbacks on API errors.
type Grader interface {
	Grade(ctx context.Context, snap GradeSnapshot) (Judgment, error)
}

// SourceGate is the System 1 fast intent check run before spending a System 2 extraction call.
type SourceGate interface {
	CheckSourceRelevance(ctx context.Context, pageURL, pageText string) (SourceGateResult, error)
}

// OfferJudge is the System 1 check on one extracted offer. Judging meaning is a model's job; that
// the evidence is on the page is checked in code.
type OfferJudge interface {
	JudgeOffer(ctx context.Context, offer OfferClaim) (OfferJudgment, error)
}

// EditJudge is the System 1 confidence check on a proposed resolution's edits.
type EditJudge interface {
	JudgeResolution(ctx context.Context, claim ResolutionClaim) (ResolutionJudgment, error)
}

// ResolutionClaim is a proposed set of edits to an offer, alongside the problem it tried to fix
// and the source blocks cited for each edit.
type ResolutionClaim struct {
	Merchant   string      `json:"merchant"`
	Offer      string      `json:"offer"`
	Problem    string      `json:"problem"`
	Assessment string      `json:"assessment"`
	Edits      []EditClaim `json:"edits"`
	Original   string      `json:"original_evidence"`
}

// EditClaim is one proposed field change and the block text cited to justify it.
type EditClaim struct {
	Field   string   `json:"field"`
	Old     string   `json:"old"`
	New     string   `json:"new"`
	Sources []string `json:"sources"`
}

// ResolutionJudgment holds calibrated Jev probabilities (0..1) on a proposed resolution.
type ResolutionJudgment struct {
	EditsSupported float64 `json:"edits_supported"`
	SameOffer      float64 `json:"same_offer"`
	FixesProblem   float64 `json:"fixes_problem"`
	Confidence     float64 `json:"confidence"` // min of the three scores
}

// OfferClaim is what an extraction says, beside the page text it rests on.
type OfferClaim struct {
	Merchant string `json:"merchant"`
	Offer    string `json:"offer"`
	Quote    string `json:"quote"`
	PageText string `json:"page_text"`
}

// OfferJudgment holds calibrated probabilities between 0 and 1.
type OfferJudgment struct {
	RightMerchant float64 `json:"right_merchant"`
	VeteransOffer float64 `json:"veterans_offer"`
	Supported     float64 `json:"supported"`
}

type OfferProblem string

const (
	ProblemMerchant    OfferProblem = "wrong_merchant"
	ProblemNotAnOffer  OfferProblem = "not_a_veterans_day_offer"
	ProblemUnsupported OfferProblem = "claim_not_supported"
)

// OfferGates are the lowest scores that pass.
type OfferGates struct {
	Hold        float64 // merchant and Veterans Day answers below this go to review
	SupportWarn float64 // a support answer below this is shown as a warning
	SupportHold float64 // a support answer below this goes to review
}

// Review returns why a person must review the offer, or "". The weakest answer wins.
func (j OfferJudgment) Review(g OfferGates) OfferProblem {
	switch {
	case j.RightMerchant < g.Hold && j.RightMerchant <= j.VeteransOffer:
		return ProblemMerchant
	case j.VeteransOffer < g.Hold:
		return ProblemNotAnOffer
	case j.Supported < g.SupportHold:
		return ProblemUnsupported
	}
	return ""
}

type SourceGateResult struct {
	Relevant   bool     `json:"relevant"`
	Confidence float64  `json:"confidence"`
	Kind       string   `json:"kind"`
	Provider   Provider `json:"provider"`
	Rationale  string   `json:"rationale,omitempty"`
}

// --- Domain Structs (top-down) ---

type GradeSnapshot struct {
	ListingID       string              `json:"listing_id"`
	BusinessID      deals.BusinessID    `json:"business_id"`
	BusinessName    string              `json:"business_name"`
	Scope           deals.Scope         `json:"scope"`
	Category        deals.Category      `json:"category"`
	Year            deals.Year          `json:"year"`
	OfferSummary    string              `json:"offer_summary"`
	Status          deals.ListingStatus `json:"status"`
	ActiveYears     []int               `json:"active_years"`
	DistinctSources int                 `json:"distinct_sources"`
}

type Judgment struct {
	ID                 string      `json:"id,omitempty"`
	DealListingID      string      `json:"deal_listing_id"`
	Provider           Provider    `json:"provider"`
	ModelName          string      `json:"model_name"`
	PredictedGrade     deals.Grade `json:"predicted_grade"`
	Confidence         float64     `json:"confidence"`
	IsLegitimateProb   float64     `json:"is_legitimate_prob"`
	CorroborationScore int         `json:"corroboration_score"`
	Rationale          string      `json:"rationale"`
	CreatedAt          time.Time   `json:"created_at,omitempty"`
}

type ItineraryRequest struct {
	// ReportFocus is what the report's highlights should be about.
	ReportFocus ReportFocus `json:"report_focus,omitempty"`
	// HeldIDs is optional. Empty filters nothing.
	HeldIDs []deals.IDProof `json:"held_ids,omitempty"`
	// StartMinute is when the trip begins, in minutes after midnight. Nil means 9:00 AM.
	StartMinute *int `json:"start_minute,omitempty"`
	// Weekday is the trip date's day, filled by the server. Nil leaves branch hours unread.
	Weekday *time.Weekday `json:"-"`
	// LocationsUnavailable is set by the server to why there are no locations: the search
	// failed or could not run. The plan is then made without Start, and must not read as if
	// none was given.
	LocationsUnavailable string `json:"-"`
	// Start asks for a plotted route: only stops with a nearby branch, ordered from here.
	Start *deals.Coords `json:"start,omitempty"`
	// Branches maps a business name to its branch near Start. The server fills it.
	Branches map[string]StopPlace `json:"-"`
	Metro    deals.MetroID        `json:"metro"`
	// IncludeUnverified also considers offers marked unverified. By default only active offers
	// are planned. Retracted and conflicting offers are never planned.
	IncludeUnverified bool             `json:"include_unverified"`
	ExcludeDD214      bool             `json:"exclude_dd214"`
	PreferLocal       bool             `json:"prefer_local"`
	MaxStops          int              `json:"max_stops"`
	Categories        []deals.Category `json:"categories,omitempty"`
	ConfidenceGate    float64          `json:"confidence_gate"`
}

type ItineraryStop struct {
	Order        int              `json:"order"`
	TimeWindow   deals.TimeWindow `json:"time_window"`
	BusinessName string           `json:"business_name"`
	Category     deals.Category   `json:"category"`
	OfferSummary string           `json:"offer_summary"`
	Address      string           `json:"address"`
	Coords       deals.Coords     `json:"coords"`
	IDRequired   deals.IDProof    `json:"id_required"`
	HoursNote    string           `json:"hours_note"`
	// The business's saved history. See deals.HistoryStrength.
	RecordedYears   []int                 `json:"recorded_years"`
	HistoryStrength deals.HistoryStrength `json:"history_strength,omitempty"`
	// History is the business's saved offers by year. It is nil if it was not loaded.
	History []deals.PastOffer `json:"history"`
	// NameMatched marks a branch found by name, not confirmed for this offer.
	NameMatched bool `json:"name_matched"`
	// LocationFoundOn is the date a reused location was retrieved from OpenStreetMap.
	LocationFoundOn string `json:"location_found_on,omitempty"`
	// Times are estimates in minutes after midnight. TimeNote says what they were checked against.
	TravelMinutes int    `json:"travel_minutes"`
	ArriveMinute  int    `json:"arrive_minute"`
	WaitMinutes   int    `json:"wait_minutes"`
	BeginMinute   int    `json:"begin_minute"`
	DwellMinutes  int    `json:"dwell_minutes"`
	TimeNote      string `json:"time_note"`
	// The saved deal behind the stop, and the page that states it.
	ListingID   string `json:"listing_id"`
	EvidenceURL string `json:"evidence_url"`
	SourceName  string `json:"source_name"`
	// OpeningHours is the branch's usual hours as OpenStreetMap lists them. Planning ignores it.
	OpeningHours string `json:"opening_hours"`
	// LegMiles is the straight-line distance from the previous stop, or from the start.
	LegMiles float64 `json:"leg_miles"`
}

// NearbyMeters is how far from the start a stop can be, about 15 miles.
const NearbyMeters = 25_000

// StopPlace is where a branch is.
type StopPlace struct {
	// FoundOn is the date a saved location was retrieved. It is empty for one just found.
	FoundOn      string
	Address      string
	OpeningHours string
	Coords       deals.Coords
}

type Itinerary struct {
	// The report on how the trip was built. See report.go.
	Funnel     Funnel      `json:"funnel"`
	Build      []BuildStep `json:"build"`
	Checks     []StopCheck `json:"checks"`
	Highlights Highlights  `json:"highlights"`
	// LocationCredit is the attribution the location data requires.
	LocationCredit string `json:"location_credit,omitempty"`
	// Incomplete says what was tried and failed. The plan was made without it.
	Incomplete    []string                 `json:"incomplete,omitempty"`
	TripDate      string                   `json:"trip_date,omitempty"`
	Factors       []PlanFactor             `json:"factors"`
	Weather       *deals.HistoricalWeather `json:"weather,omitempty"`
	Start         *deals.Coords            `json:"start,omitempty"`
	TotalMiles    float64                  `json:"total_miles"`
	Metro         deals.MetroID            `json:"metro"`
	Provider      Provider                 `json:"provider"`
	ModelName     string                   `json:"model_name"`
	Summary       string                   `json:"summary"`
	Stops         []ItineraryStop          `json:"stops"`
	GoogleMapsURL string                   `json:"google_maps_url"`
	GeneratedAt   time.Time                `json:"generated_at"`
}

// Service composes explicit Grader, Planner, SourceGate, and optional source Extractor providers.
type Service struct {
	Grader Grader
	// Highlighter chooses a trip report's highlights. It is nil without a Claude key.
	Highlighter     HighlightChooser
	SourceGate      SourceGate
	OfferJudge      OfferJudge // nil without a Jev key
	Extractor       *ClaudeClient
	GraderProvider  Provider
	PlannerProvider Provider
	MaxInputBytes   int
}

// NewService selects Jev / Claude when their API keys are configured, or explicitly
// runs in deterministic mode when keys are unset. Remote errors are never silently swallowed.
func NewService(cfg config.Config) (Service, error) {
	local := DeterministicEngine{}
	maxInputBytes := cfg.AI.MaxInputBytes
	if maxInputBytes <= 0 {
		maxInputBytes = 96 << 10
	}
	svc := Service{
		Grader:          local,
		SourceGate:      local,
		GraderProvider:  ProviderDeterministic,
		PlannerProvider: ProviderDeterministic,
		MaxInputBytes:   maxInputBytes,
	}

	timeout := time.Duration(cfg.AI.TimeoutSeconds) * time.Second
	if cfg.Secrets.TypesafeAPIKey != "" {
		jev, err := NewJevClient(JevConfig{
			BaseURL:          cfg.AI.TypesafeBaseURL,
			APIKey:           cfg.Secrets.TypesafeAPIKey,
			Model:            cfg.AI.JevModel,
			Timeout:          timeout,
			MaxInputBytes:    maxInputBytes,
			MaxResponseBytes: cfg.AI.MaxResponseBytes,
			ConfidenceGate:   cfg.AI.DefaultConfidenceGate,
		})
		if err != nil {
			return Service{}, err
		}
		svc.Grader = jev
		svc.SourceGate = jev
		svc.OfferJudge = jev
		svc.GraderProvider = ProviderJev
	}
	if cfg.Secrets.AnthropicAPIKey != "" {
		claude, err := NewClaudeClient(ClaudeConfig{
			BaseURL:              cfg.AI.AnthropicBaseURL,
			APIKey:               cfg.Secrets.AnthropicAPIKey,
			Model:                cfg.AI.ClaudeModel,
			Timeout:              timeout,
			MaxResponseBytes:     cfg.AI.MaxResponseBytes,
			MaxOutputTokens:      cfg.AI.MaxOutputTokens,
			ThinkingBudgetTokens: cfg.AI.ThinkingBudgetTokens,
		})
		if err != nil {
			return Service{}, err
		}
		// Choosing highlights is a small selection, so it uses the faster model.
		svc.Highlighter = claude.WithModel(cfg.AI.ExtractionModel).ChooseHighlights
		svc.PlannerProvider = ProviderClaude

		extractionTimeout := time.Duration(cfg.AI.ExtractionTimeoutSeconds) * time.Second
		if extractionTimeout <= 0 {
			extractionTimeout = timeout
		}
		extractionModel := cfg.AI.ExtractionModel
		if extractionModel == "" {
			extractionModel = cfg.AI.ClaudeModel
		}
		extractor, err := NewClaudeClient(ClaudeConfig{
			BaseURL:              cfg.AI.AnthropicBaseURL,
			APIKey:               cfg.Secrets.AnthropicAPIKey,
			Model:                extractionModel,
			Timeout:              extractionTimeout,
			MaxResponseBytes:     cfg.AI.MaxResponseBytes,
			MaxOutputTokens:      cfg.AI.MaxOutputTokens,
			ThinkingBudgetTokens: cfg.AI.ThinkingBudgetTokens,
		})
		if err != nil {
			return Service{}, err
		}
		svc.Extractor = extractor
	}
	return svc, nil
}

// BuildGoogleMapsURL creates a zero-key multi-stop Google Maps Directions URL.
func BuildGoogleMapsURL(stops []ItineraryStop) string {
	if len(stops) == 0 {
		return ""
	}
	coordStr := func(c deals.Coords) string {
		return fmt.Sprintf("%.5f,%.5f", c.Lat, c.Lon)
	}
	// A stop without coordinates would send the driver to 0,0, so it is left off the link.
	located := make([]ItineraryStop, 0, len(stops))
	for _, s := range stops {
		if s.Coords.Lat != 0 || s.Coords.Lon != 0 {
			located = append(located, s)
		}
	}
	stops = located
	if len(stops) == 0 {
		return ""
	}
	params := url.Values{}
	params.Set("api", "1")
	params.Set("travelmode", "driving")
	params.Set("destination", coordStr(stops[len(stops)-1].Coords))

	if len(stops) > 1 {
		waypoints := make([]string, 0, len(stops)-1)
		for _, s := range stops[:len(stops)-1] {
			waypoints = append(waypoints, coordStr(s.Coords))
		}
		params.Set("waypoints", strings.Join(waypoints, "|"))
	}
	return "https://www.google.com/maps/dir/?" + params.Encode()
}
