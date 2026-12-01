package deals

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var ErrInvalidInput = errors.New("invalid input")

// --- Core Entities (top-down: primary data model first) ---

type Socials struct {
	Instagram string `json:"instagram,omitempty"`
	Facebook  string `json:"facebook,omitempty"`
	X         string `json:"x,omitempty"`
}

type Business struct {
	ID         BusinessID `json:"id"`
	Name       string     `json:"name"`
	Scope      Scope      `json:"scope"`
	Category   Category   `json:"category"`
	WebsiteURL string     `json:"website_url"`
	Socials    Socials    `json:"socials"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type Location struct {
	ID         string     `json:"id"`
	BusinessID BusinessID `json:"business_id"`
	Metro      MetroID    `json:"metro"`
	Address    string     `json:"address"`
	City       string     `json:"city"`
	State      string     `json:"state"`
	Coords     Coords     `json:"coords"`
	Phone      string     `json:"phone"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type Listing struct {
	ID            string        `json:"id"`
	BusinessID    BusinessID    `json:"business_id"`
	LocationID    *string       `json:"location_id,omitempty"`
	Year          Year          `json:"year"`
	OfferKey      string        `json:"offer_key"` // tells apart a business's offers in one year
	OfferSummary  string        `json:"offer_summary"`
	TimeWindow    TimeWindow    `json:"time_window"`
	Fulfillment   Fulfillment   `json:"fulfillment"`
	IDRequired    IDProof       `json:"id_required"`
	HoursNote     string        `json:"hours_note"`
	Status        ListingStatus `json:"status"`
	AIVerified    bool          `json:"ai_verified"`
	HumanVerified bool          `json:"human_verified"`
	HumanOverride *Override     `json:"human_override,omitempty"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
}

type Evidence struct {
	ID            string     `json:"id,omitempty"`
	DealListingID string     `json:"deal_listing_id"`
	SourceType    SourceType `json:"source_type"`
	SourceName    string     `json:"source_name"`
	EvidenceURL   string     `json:"evidence_url"`
	Excerpt       string     `json:"excerpt"`
	ObservedAt    time.Time  `json:"observed_at,omitempty"`
}

type LiveUpdate struct {
	ID            string     `json:"id,omitempty"`
	LocationID    string     `json:"location_id"`
	DealListingID *string    `json:"deal_listing_id,omitempty"`
	UpdateType    UpdateType `json:"update_type"`
	WaitMinutes   *int       `json:"wait_minutes,omitempty"`
	Note          string     `json:"note"`
	ReportedBy    Reporter   `json:"reported_by"`
	CreatedAt     time.Time  `json:"created_at,omitempty"`
}

// --- Read Models (returned by joined queries to the API & UI) ---

// NavigatorDeal is the deal-centric view for the Live Navigator map and list.
type NavigatorDeal struct {
	ListingID     string        `json:"listing_id"`
	LocationID    string        `json:"location_id"`
	BusinessID    BusinessID    `json:"business_id"`
	BusinessName  string        `json:"business_name"`
	Scope         Scope         `json:"scope"`
	Category      Category      `json:"category"`
	WebsiteURL    string        `json:"website_url,omitempty"`
	Socials       Socials       `json:"socials"`
	Metro         MetroID       `json:"metro"`
	Address       string        `json:"address"`
	City          string        `json:"city"`
	State         string        `json:"state"`
	Phone         string        `json:"phone,omitempty"`
	Coords        Coords        `json:"coords"`
	Year          Year          `json:"year"`
	OfferSummary  string        `json:"offer_summary"`
	TimeWindow    TimeWindow    `json:"time_window"`
	Fulfillment   Fulfillment   `json:"fulfillment"`
	IDRequired    IDProof       `json:"id_required"`
	HoursNote     string        `json:"hours_note"`
	Status        ListingStatus `json:"status"`
	AIVerified    bool          `json:"ai_verified"`
	HumanVerified bool          `json:"human_verified"`
	HumanOverride *Override     `json:"human_override,omitempty"`
	EvidenceURL   string        `json:"evidence_url,omitempty"`
	SourceName    string        `json:"source_name,omitempty"`
	// RecordedYears are the years, up to this listing's, in which the business has an active listing.
	RecordedYears   []int           `json:"recorded_years"`
	HistoryStrength HistoryStrength `json:"history_strength,omitempty"`
}

// --- Boundary Constructors (Parse, Don't Validate) ---

type BusinessInput struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Scope      string  `json:"scope"`
	Category   string  `json:"category"`
	WebsiteURL string  `json:"website_url"`
	Socials    Socials `json:"socials"`
}

func ParseBusiness(in BusinessInput) (Business, error) {
	id, err := ParseBusinessID(in.ID)
	if err != nil {
		return Business{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Business{}, fmt.Errorf("%w: business name is required", ErrInvalidInput)
	}
	scope, err := ParseScope(in.Scope)
	if err != nil {
		return Business{}, err
	}
	category, err := ParseCategory(in.Category)
	if err != nil {
		return Business{}, err
	}
	// The website becomes a link on the page, so only a web address is accepted:
	// a "javascript:" address would run in the reader's browser.
	website := strings.TrimSpace(in.WebsiteURL)
	if website != "" {
		u, err := url.Parse(website)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Business{}, fmt.Errorf("%w: website must be an http or https address", ErrInvalidInput)
		}
	}
	return Business{
		ID:         id,
		Name:       name,
		Scope:      scope,
		Category:   category,
		WebsiteURL: website,
		Socials: Socials{
			Instagram: strings.TrimSpace(in.Socials.Instagram),
			Facebook:  strings.TrimSpace(in.Socials.Facebook),
			X:         strings.TrimSpace(in.Socials.X),
		},
	}, nil
}

type LocationInput struct {
	BusinessID string  `json:"business_id"`
	Metro      string  `json:"metro"`
	Address    string  `json:"address"`
	City       string  `json:"city"`
	State      string  `json:"state"`
	Lat        float64 `json:"lat"`
	Lon        float64 `json:"lon"`
	Phone      string  `json:"phone"`
}

func ParseLocation(in LocationInput) (Location, error) {
	businessID, err := ParseBusinessID(in.BusinessID)
	if err != nil {
		return Location{}, err
	}
	metro, err := ParseMetro(in.Metro)
	if err != nil {
		return Location{}, err
	}
	address := strings.TrimSpace(in.Address)
	if address == "" {
		return Location{}, fmt.Errorf("%w: location address is required", ErrInvalidInput)
	}
	city := strings.TrimSpace(in.City)
	if city == "" {
		return Location{}, fmt.Errorf("%w: location city is required", ErrInvalidInput)
	}
	state := strings.TrimSpace(strings.ToUpper(in.State))
	if len(state) != 2 {
		return Location{}, fmt.Errorf("%w: state %q must be a 2-letter code", ErrInvalidInput, in.State)
	}
	coords, err := ParseCoords(in.Lat, in.Lon)
	if err != nil {
		return Location{}, err
	}
	return Location{
		BusinessID: businessID,
		Metro:      metro.ID,
		Address:    address,
		City:       city,
		State:      state,
		Coords:     coords,
		Phone:      strings.TrimSpace(in.Phone),
	}, nil
}

// Override records that a person overrode a check. The server sets Username and At; the browser
// supplies only the reason.
type Override struct {
	Reason   string    `json:"reason"`
	Username string    `json:"username"`
	At       time.Time `json:"at"`
	Problem  string    `json:"problem"` // what the check said
}

func ParseOverride(reason, username, problem string, at time.Time) (Override, error) {
	reason, username = strings.TrimSpace(reason), strings.TrimSpace(username)
	if username == "" {
		return Override{}, fmt.Errorf("%w: the server has no username, so nothing can be overridden", ErrInvalidInput)
	}
	if reason == "" || len(reason) > 500 {
		return Override{}, fmt.Errorf("%w: override_reason is required (500 characters at most)", ErrInvalidInput)
	}
	return Override{Reason: reason, Username: username, At: at.UTC(), Problem: problem}, nil
}

// MainOffer is the key of a listing that does not say which of a business's offers it is.
const MainOffer = "main"

type ListingInput struct {
	BusinessID    string  `json:"business_id"`
	LocationID    *string `json:"location_id,omitempty"`
	Year          int     `json:"year"`
	OfferKey      string  `json:"offer_key,omitempty"`
	OfferSummary  string  `json:"offer_summary"`
	TimeWindow    string  `json:"time_window"`
	Fulfillment   string  `json:"fulfillment"`
	IDRequired    string  `json:"id_required"`
	HoursNote     string  `json:"hours_note"`
	Status        string  `json:"status"`
	AIVerified    bool    `json:"ai_verified"`
	HumanVerified bool    `json:"human_verified"`
}

func ParseListing(in ListingInput) (Listing, error) {
	businessID, err := ParseBusinessID(in.BusinessID)
	if err != nil {
		return Listing{}, err
	}
	year, err := ParseYear(in.Year)
	if err != nil {
		return Listing{}, err
	}
	summary := strings.TrimSpace(in.OfferSummary)
	if summary == "" {
		return Listing{}, fmt.Errorf("offer_summary is required")
	}
	offerKey := strings.TrimSpace(in.OfferKey)
	if offerKey == "" {
		offerKey = MainOffer
	}
	timeWindow, err := ParseTimeWindow(in.TimeWindow)
	if err != nil {
		return Listing{}, err
	}
	fulfillment, err := ParseFulfillment(in.Fulfillment)
	if err != nil {
		return Listing{}, err
	}
	idRequired, err := ParseIDProof(in.IDRequired)
	if err != nil {
		return Listing{}, err
	}
	statusRaw := in.Status
	if strings.TrimSpace(statusRaw) == "" {
		statusRaw = string(StatusActive)
	}
	status, err := ParseListingStatus(statusRaw)
	if err != nil {
		return Listing{}, err
	}
	return Listing{
		BusinessID:    businessID,
		LocationID:    in.LocationID,
		Year:          year,
		OfferKey:      offerKey,
		OfferSummary:  summary,
		TimeWindow:    timeWindow,
		Fulfillment:   fulfillment,
		IDRequired:    idRequired,
		HoursNote:     strings.TrimSpace(in.HoursNote),
		Status:        status,
		AIVerified:    in.AIVerified,
		HumanVerified: in.HumanVerified,
	}, nil
}

type EvidenceInput struct {
	DealListingID string `json:"deal_listing_id"`
	SourceType    string `json:"source_type"`
	SourceName    string `json:"source_name"`
	EvidenceURL   string `json:"evidence_url"`
	Excerpt       string `json:"excerpt"`
}

func ParseEvidence(in EvidenceInput) (Evidence, error) {
	sourceType, err := ParseSourceType(in.SourceType)
	if err != nil {
		return Evidence{}, err
	}
	sourceName := strings.TrimSpace(in.SourceName)
	if sourceName == "" {
		return Evidence{}, fmt.Errorf("%w: source_name is required", ErrInvalidInput)
	}
	excerpt := strings.TrimSpace(in.Excerpt)
	if excerpt == "" {
		return Evidence{}, fmt.Errorf("%w: excerpt is required", ErrInvalidInput)
	}
	return Evidence{
		DealListingID: strings.TrimSpace(in.DealListingID),
		SourceType:    sourceType,
		SourceName:    sourceName,
		EvidenceURL:   strings.TrimSpace(in.EvidenceURL),
		Excerpt:       excerpt,
	}, nil
}

type LiveUpdateInput struct {
	LocationID    string  `json:"location_id"`
	DealListingID *string `json:"deal_listing_id,omitempty"`
	UpdateType    string  `json:"update_type"`
	WaitMinutes   *int    `json:"wait_minutes,omitempty"`
	Note          string  `json:"note"`
	ReportedBy    string  `json:"reported_by"`
}

func ParseLiveUpdate(in LiveUpdateInput) (LiveUpdate, error) {
	locID := strings.TrimSpace(in.LocationID)
	if locID == "" {
		return LiveUpdate{}, fmt.Errorf("%w: location_id is required", ErrInvalidInput)
	}
	updateType, err := ParseUpdateType(in.UpdateType)
	if err != nil {
		return LiveUpdate{}, err
	}
	if in.WaitMinutes != nil && *in.WaitMinutes < 0 {
		return LiveUpdate{}, fmt.Errorf("%w: wait_minutes must be >= 0", ErrInvalidInput)
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return LiveUpdate{}, fmt.Errorf("%w: note is required", ErrInvalidInput)
	}
	reporterRaw := strings.TrimSpace(in.ReportedBy)
	if reporterRaw == "" {
		reporterRaw = string(ReporterUser)
	}
	reporter, err := ParseReporter(reporterRaw)
	if err != nil {
		return LiveUpdate{}, err
	}
	return LiveUpdate{
		LocationID:    locID,
		DealListingID: in.DealListingID,
		UpdateType:    updateType,
		WaitMinutes:   in.WaitMinutes,
		Note:          note,
		ReportedBy:    reporter,
	}, nil
}

// --- Domain Primitives & Enums ---

var businessIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type BusinessID string

func ParseBusinessID(raw string) (BusinessID, error) {
	id := strings.TrimSpace(strings.ToLower(raw))
	if !businessIDPattern.MatchString(id) {
		return "", fmt.Errorf("%w: business_id %q must be lowercase alphanumeric with hyphens", ErrInvalidInput, raw)
	}
	return BusinessID(id), nil
}

type Scope string

const (
	ScopeNationalFranchise Scope = "national_franchise"
	ScopeLocal             Scope = "local"
)

func ParseScope(raw string) (Scope, error) {
	s := Scope(strings.TrimSpace(raw))
	switch s {
	case ScopeNationalFranchise, ScopeLocal:
		return s, nil
	default:
		return "", fmt.Errorf("invalid scope %q", raw)
	}
}

type Category string

const (
	CategoryFoodDrink  Category = "food_drink"
	CategoryRetail     Category = "retail"
	CategoryService    Category = "service"
	CategoryAttraction Category = "attraction"
)

func ParseCategory(raw string) (Category, error) {
	c := Category(strings.TrimSpace(raw))
	switch c {
	case CategoryFoodDrink, CategoryRetail, CategoryService, CategoryAttraction:
		return c, nil
	default:
		return "", fmt.Errorf("invalid category %q", raw)
	}
}

type TimeWindow string

const (
	TimeWindowMorning TimeWindow = "morning"
	TimeWindowMidday  TimeWindow = "midday"
	TimeWindowEvening TimeWindow = "evening"
	TimeWindowAllDay  TimeWindow = "all_day"
	TimeWindowUnknown TimeWindow = "unknown"
)

func ParseTimeWindow(raw string) (TimeWindow, error) {
	t := TimeWindow(strings.TrimSpace(raw))
	switch t {
	case TimeWindowMorning, TimeWindowMidday, TimeWindowEvening, TimeWindowAllDay, TimeWindowUnknown:
		return t, nil
	default:
		return "", fmt.Errorf("invalid time_window %q", raw)
	}
}

type Fulfillment string

const (
	FulfillmentInPerson Fulfillment = "in_person"
	FulfillmentOnline   Fulfillment = "online"
	FulfillmentEither   Fulfillment = "either"
	FulfillmentUnknown  Fulfillment = "unknown"
)

func ParseFulfillment(raw string) (Fulfillment, error) {
	f := Fulfillment(strings.TrimSpace(raw))
	switch f {
	case FulfillmentInPerson, FulfillmentOnline, FulfillmentEither, FulfillmentUnknown:
		return f, nil
	default:
		return "", fmt.Errorf("invalid fulfillment %q", raw)
	}
}

type IDProof string

const (
	IDProofMilitaryID IDProof = "military_id"
	IDProofVACard     IDProof = "va_card"
	IDProofDD214      IDProof = "dd214"
	IDProofAnyProof   IDProof = "any_proof"
	IDProofNoneStated IDProof = "none_stated"
)

func ParseIDProof(raw string) (IDProof, error) {
	p := IDProof(strings.TrimSpace(raw))
	switch p {
	case IDProofMilitaryID, IDProofVACard, IDProofDD214, IDProofAnyProof, IDProofNoneStated:
		return p, nil
	default:
		return "", fmt.Errorf("invalid id_required %q", raw)
	}
}

type ListingStatus string

const (
	StatusActive      ListingStatus = "active"
	StatusUnverified  ListingStatus = "unverified"
	StatusConflicting ListingStatus = "conflicting"
	StatusRetracted   ListingStatus = "retracted"
)

func ParseListingStatus(raw string) (ListingStatus, error) {
	s := ListingStatus(strings.TrimSpace(raw))
	switch s {
	case StatusActive, StatusUnverified, StatusConflicting, StatusRetracted:
		return s, nil
	default:
		return "", fmt.Errorf("invalid status %q", raw)
	}
}

type Grade string

const (
	GradeConfirmed Grade = "confirmed"
	GradeLikely    Grade = "likely"
	GradePossible  Grade = "possible"
	GradeUnsure    Grade = "unsure"
)

func ParseGrade(raw string) (Grade, error) {
	g := Grade(strings.TrimSpace(raw))
	switch g {
	case GradeConfirmed, GradeLikely, GradePossible, GradeUnsure:
		return g, nil
	default:
		return "", fmt.Errorf("invalid grade %q", raw)
	}
}

type Year int

func ParseYear(raw int) (Year, error) {
	if raw < 2015 || raw > 2100 {
		return 0, fmt.Errorf("%w: year %d must be between 2015 and 2100", ErrInvalidInput, raw)
	}
	return Year(raw), nil
}

type Coords struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

func ParseCoords(lat, lon float64) (Coords, error) {
	if lat < -90 || lat > 90 {
		return Coords{}, fmt.Errorf("%w: lat %f must be between -90 and 90", ErrInvalidInput, lat)
	}
	if lon < -180 || lon > 180 {
		return Coords{}, fmt.Errorf("%w: lon %f must be between -180 and 180", ErrInvalidInput, lon)
	}
	return Coords{Lat: lat, Lon: lon}, nil
}

type SourceType string

const (
	SourceOfficialBrand SourceType = "official_brand"
	SourceLocalNews     SourceType = "local_news"
	SourceMilitaryList  SourceType = "military_list"
	SourceSocialReddit  SourceType = "social_reddit"
	SourceAtypicalTip   SourceType = "atypical_tip"
)

func ParseSourceType(raw string) (SourceType, error) {
	s := SourceType(strings.TrimSpace(raw))
	switch s {
	case SourceOfficialBrand, SourceLocalNews, SourceMilitaryList, SourceSocialReddit, SourceAtypicalTip:
		return s, nil
	default:
		return "", fmt.Errorf("%w: invalid source_type %q", ErrInvalidInput, raw)
	}
}

type UpdateType string

const (
	UpdateOpen         UpdateType = "open"
	UpdateWaitTime     UpdateType = "wait_time"
	UpdateSoldOut      UpdateType = "sold_out"
	UpdateDealModified UpdateType = "deal_modified"
	UpdateNewDiscovery UpdateType = "new_discovery"
)

func ParseUpdateType(raw string) (UpdateType, error) {
	u := UpdateType(strings.TrimSpace(raw))
	switch u {
	case UpdateOpen, UpdateWaitTime, UpdateSoldOut, UpdateDealModified, UpdateNewDiscovery:
		return u, nil
	default:
		return "", fmt.Errorf("%w: invalid update_type %q", ErrInvalidInput, raw)
	}
}

type Reporter string

const (
	ReporterSeedSim     Reporter = "seed_sim"
	ReporterUser        Reporter = "user"
	ReporterAgentIntake Reporter = "agent_intake"
)

func ParseReporter(raw string) (Reporter, error) {
	r := Reporter(strings.TrimSpace(raw))
	switch r {
	case ReporterSeedSim, ReporterUser, ReporterAgentIntake:
		return r, nil
	default:
		return "", fmt.Errorf("%w: invalid reported_by %q", ErrInvalidInput, raw)
	}
}
