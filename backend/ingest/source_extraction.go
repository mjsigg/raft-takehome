package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"golang.org/x/net/html"
)

type SourceExtractor interface {
	ExtractJSON(ctx context.Context, instructions, pageText string, schema json.RawMessage) (json.RawMessage, error)
}

type EligibilityTag string

const (
	EligibilityVeterans   EligibilityTag = "veterans"
	EligibilityActiveDuty EligibilityTag = "active_duty"
	EligibilityReserve    EligibilityTag = "reserve_guard"
	EligibilitySpouses    EligibilityTag = "military_spouses"
	EligibilityFamilies   EligibilityTag = "families_dependents"
	EligibilityGoldStar   EligibilityTag = "gold_star"
)

func ParseEligibilityTag(raw string) (EligibilityTag, error) {
	switch EligibilityTag(strings.TrimSpace(strings.ToLower(raw))) {
	case EligibilityVeterans:
		return EligibilityVeterans, nil
	case EligibilityActiveDuty:
		return EligibilityActiveDuty, nil
	case EligibilityReserve:
		return EligibilityReserve, nil
	case EligibilitySpouses:
		return EligibilitySpouses, nil
	case EligibilityFamilies:
		return EligibilityFamilies, nil
	case EligibilityGoldStar:
		return EligibilityGoldStar, nil
	default:
		return "", fmt.Errorf("invalid eligibility tag: %q", raw)
	}
}

// EligibilityTags stores normalized eligibility enum tags and gracefully
// normalizes legacy free-text eligibility strings from cached rows.
type EligibilityTags []EligibilityTag

func (e *EligibilityTags) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*e = nil
		return nil
	}
	if trimmed[0] == '"' {
		var legacy string
		if err := json.Unmarshal(trimmed, &legacy); err != nil {
			return err
		}
		*e = NormalizeEligibilityText(legacy)
		return nil
	}
	var rawTags []string
	if err := json.Unmarshal(trimmed, &rawTags); err != nil {
		return err
	}
	out := make([]EligibilityTag, 0, len(rawTags))
	seen := make(map[EligibilityTag]bool, len(rawTags))
	for _, r := range rawTags {
		tag, err := ParseEligibilityTag(r)
		if err != nil {
			return err
		}
		if !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	*e = out
	return nil
}

// NormalizeEligibilityText maps free-form eligibility prose to normalized tags.
func NormalizeEligibilityText(raw string) []EligibilityTag {
	lower := strings.ToLower(raw)
	if strings.TrimSpace(lower) == "" {
		return nil
	}
	var out []EligibilityTag
	add := func(tag EligibilityTag) {
		for _, existing := range out {
			if existing == tag {
				return
			}
		}
		out = append(out, tag)
	}
	if strings.Contains(lower, "veteran") || strings.Contains(lower, "retired") || strings.Contains(lower, "former military") {
		add(EligibilityVeterans)
	}
	if strings.Contains(lower, "active-duty") || strings.Contains(lower, "active duty") || strings.Contains(lower, "service member") || strings.Contains(lower, "servicemember") || strings.Contains(lower, "military member") || strings.Contains(lower, "military personnel") {
		add(EligibilityActiveDuty)
	}
	if strings.Contains(lower, "reserve") || strings.Contains(lower, "reservist") || strings.Contains(lower, "national guard") || strings.Contains(lower, "guard") {
		add(EligibilityReserve)
	}
	if strings.Contains(lower, "spouse") {
		add(EligibilitySpouses)
	}
	if strings.Contains(lower, "famil") || strings.Contains(lower, "dependent") {
		add(EligibilityFamilies)
	}
	if strings.Contains(lower, "gold star") {
		add(EligibilityGoldStar)
	}
	return out
}

type ObservedListing struct {
	ObservedMerchant string          `json:"observed_merchant"`
	OfferSummary     string          `json:"offer_summary"`
	Scope            *deals.Scope    `json:"scope,omitempty"`
	Category         *deals.Category `json:"category,omitempty"`
	StatedDates      *string         `json:"stated_dates"`
	Year             *int            `json:"year"`
	ValidFrom        *string         `json:"valid_from"`
	ValidThrough     *string         `json:"valid_through"`
	Eligibility      EligibilityTags `json:"eligibility"`
	RequiresID       *bool           `json:"requires_id"`
	IDProof          *string         `json:"id_proof"`
	LocationScope    *string         `json:"location_scope"`
}

type SourceListing struct {
	ObservedListing
	Status deals.ListingStatus `json:"status"`
}

type CandidateState string

const (
	CandidateComplete   CandidateState = "complete"
	CandidateIncomplete CandidateState = "incomplete"
	CandidateError      CandidateState = "error"
)

// DBMatch says how an offer relates to the saved deals. It is worked out on each read.
type DBMatch string

const (
	DBSaved    DBMatch = "saved"    // this exact offer
	DBPossible DBMatch = "possible" // the same business; a person must say if it is the same offer
)

type SourceCandidate struct {
	State         CandidateState    `json:"state"`
	MissingFields []string          `json:"missing_fields,omitempty"`
	ParseErrors   []string          `json:"parse_errors,omitempty"`
	Error         string            `json:"error,omitempty"`
	AlreadyInDB   bool              `json:"already_in_db,omitempty"`
	DBMatch       DBMatch           `json:"db_match,omitempty"`
	Listing       SourceListing     `json:"listing"`
	Evidence      deals.Evidence    `json:"evidence"`
	DetailURL     string            `json:"detail_url,omitempty"`
	Citations     *Citations        `json:"citations,omitempty"`
	Judgment      *ai.OfferJudgment `json:"judgment,omitempty"`
	Warning       string            `json:"warning,omitempty"` // shown to the reviewer; the offer still passes
	Override      *deals.Override   `json:"human_override,omitempty"`
	// Resolution is what a second look found. It is a proposal: nothing above changes until a person accepts it.
	Resolution     *ResolutionRecord `json:"resolution,omitempty"`
	LinkedEvidence *LinkedEvidence   `json:"linked_evidence,omitempty"`
	Overridable    bool              `json:"overridable,omitempty"` // a hint for the page; promotion checks again
}

// XPostFinder locates public X (Twitter) status post URLs for a handle when X_BEARER_TOKEN is unset.
type XPostFinder interface {
	FindXPostURLs(ctx context.Context, handle string, year int) ([]string, error)
}

// SourceOptions scopes a depth-1 follow-up run to a single merchant.
type SourceOptions struct {
	FocusMerchant string
	Depth         int
	CachedDoc     *SourceDocument
	BypassGate    bool
	// PageOverride is who overrode the page check, when BypassGate is set.
	PageOverride *deals.Override
	// ParentID links a child run to the page whose candidate produced it.
	ParentID string
	Limits   SourceLimits
	// Judge checks each extracted offer; nil skips the check.
	Judge ai.OfferJudge
	Gates ai.OfferGates
	// FollowLinksOnly skips the page itself and follows its next unchecked links.
	FollowLinksOnly bool
	// XPostFinder locates public X status URLs for profile scraping when X_BEARER_TOKEN is unset.
	XPostFinder XPostFinder
}

// SourcePrompts exposes the exact System 1 gate criteria, System 2 normalization
// prompt, and enforced JSON schema for UI observability.
type SourcePrompts struct {
	GatePrompt      string          `json:"gate_prompt"`
	NormalizePrompt string          `json:"normalize_prompt"`
	NormalizeSchema json.RawMessage `json:"normalize_schema"`
}

const sourceGatePrompt = `Classify whether this public web page describes Veterans Day or military appreciation offers. Return is_deal_source (0-1 probability) and source_kind (roundup | single_venue | news | unrelated).`

func PipelinePrompts() SourcePrompts {
	return SourcePrompts{
		GatePrompt:      sourceGatePrompt,
		NormalizePrompt: citationInstructions,
		NormalizeSchema: json.RawMessage(sourceOfferSchema),
	}
}

// normalizeInstructions is the exact System 2 prompt sent for a document and shown in the UI.
func normalizeInstructions(focusMerchant string) string {
	if focus := strings.TrimSpace(focusMerchant); focus != "" {
		return citationInstructions + fmt.Sprintf("\nFocus only on offers for %q; ignore unrelated merchants.", focus)
	}
	return citationInstructions
}

const sourceOfferSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["candidates"],
  "properties": {
    "candidates": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "observed_merchant", "offer_summary", "scope", "category",
          "stated_dates", "year", "valid_from", "valid_through",
          "eligibility", "requires_id", "id_proof", "location_scope",
          "merchant_blocks", "offer_blocks", "detail_blocks"
        ],
        "properties": {
          "observed_merchant": { "type": "string" },
          "offer_summary": { "type": "string" },
          "scope": { "anyOf": [{ "type": "string", "enum": ["local", "national_franchise"] }, { "type": "null" }] },
          "category": { "anyOf": [{ "type": "string", "enum": ["food_drink", "retail", "service", "attraction"] }, { "type": "null" }] },
          "stated_dates": { "type": ["string", "null"] },
          "year": { "type": ["integer", "null"] },
          "valid_from": { "type": ["string", "null"] },
          "valid_through": { "type": ["string", "null"] },
          "eligibility": {
            "type": "array",
            "items": {
              "type": "string",
              "enum": ["veterans", "active_duty", "reserve_guard", "military_spouses", "families_dependents", "gold_star"]
            }
          },
          "requires_id": { "type": ["boolean", "null"] },
          "id_proof": { "type": ["string", "null"] },
          "location_scope": { "type": ["string", "null"] },
          "merchant_blocks": { "type": "array", "items": { "type": "string" } },
          "offer_blocks": { "type": "array", "items": { "type": "string" } },
          "detail_blocks": { "type": "array", "items": { "type": "string" } }
        }
      }
    }
  }
}`

const (
	maxCandidatesPerChunk = 25
)

func computeCandidateState(l ObservedListing) (CandidateState, []string) {
	var missing []string
	if l.Year == nil {
		missing = append(missing, "year")
	}
	if l.StatedDates == nil || strings.TrimSpace(*l.StatedDates) == "" {
		missing = append(missing, "stated_dates")
	}
	if l.Scope == nil {
		missing = append(missing, "scope")
	}
	if l.Category == nil {
		missing = append(missing, "category")
	}
	if l.IDProof == nil || strings.TrimSpace(*l.IDProof) == "" {
		missing = append(missing, "id_proof")
	}
	if l.LocationScope == nil || strings.TrimSpace(*l.LocationScope) == "" {
		missing = append(missing, "location_scope")
	}
	if len(missing) > 0 {
		return CandidateIncomplete, missing
	}
	return CandidateComplete, nil
}

func decodeSourceJSON(raw []byte, out any) error {
	decode := json.NewDecoder(bytes.NewReader(raw))
	decode.DisallowUnknownFields()
	if err := decode.Decode(out); err != nil {
		return err
	}
	if decode.Decode(new(any)) != io.EOF {
		return fmt.Errorf("unexpected trailing JSON")
	}
	return nil
}

// kindSingleVenue is the gate's verdict for a page about one merchant.
const kindSingleVenue = "single_venue"

// singleVenue trusts only a model's verdict. The keyword gate says single_venue by default, and a
// guess must not loosen grounding.
func singleVenue(doc SourceDocument) bool {
	return doc.GateKind == kindSingleVenue && doc.GateProvider != ai.ProviderDeterministic
}

// foldText lowers case and unifies quote marks rune for rune, so positions match the original.
func foldText(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '’', '‘', 'ʼ':
			return '\''
		case '“', '”':
			return '"'
		}
		return unicode.ToLower(r)
	}, s)
}

// containsName finds name in text as whole words. Both must be folded.
func containsName(text, name string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		if !wordBefore(text, start) {
			if next, _ := utf8.DecodeRuneInString(text[end:]); !unicode.IsLetter(next) && !unicode.IsNumber(next) {
				return true
			}
		}
		from = start + 1
	}
}

// wordBefore reports whether a letter or number sits directly before position i.
func wordBefore(text string, i int) bool {
	prev, _ := utf8.DecodeLastRuneInString(text[:i])
	return unicode.IsLetter(prev) || unicode.IsNumber(prev)
}

// supportedFields removes any value the excerpt does not state and reports each removal.
func supportedFields(listing ObservedListing, excerpt string) (ObservedListing, []SourceIssue) {
	var issues []SourceIssue
	remove := func(field, value string) {
		issues = append(issues, SourceIssue{Level: IssueField, Stage: StageNormalize, Code: IssueFieldUnstated,
			Merchant: listing.ObservedMerchant, Field: field, Detail: fmt.Sprintf("%q is not stated in the excerpt", value)})
	}
	for _, f := range []struct {
		name  string
		value **string
	}{
		{"stated_dates", &listing.StatedDates}, {"id_proof", &listing.IDProof}, {"location_scope", &listing.LocationScope},
	} {
		if v := *f.value; v != nil && (strings.TrimSpace(*v) == "" || !strings.Contains(foldText(excerpt), foldText(*v))) {
			remove(f.name, *v)
			*f.value = nil
		}
	}
	if listing.LocationScope != nil && isRedemptionMode(*listing.LocationScope) {
		issues = append(issues, SourceIssue{Level: IssueField, Stage: StageNormalize, Code: IssueFieldUnstated,
			Merchant: listing.ObservedMerchant, Field: "location_scope", Detail: fmt.Sprintf("%q is a redemption mode, not a location", *listing.LocationScope)})
		listing.LocationScope = nil
	}
	if y := listing.Year; y != nil && (listing.StatedDates == nil || *y < 1000 || *y > 9999 ||
		!strings.Contains(*listing.StatedDates, strconv.Itoa(*y))) {
		remove("year", strconv.Itoa(*y))
		listing.Year = nil
	}
	for _, f := range []struct {
		name  string
		value **string
	}{
		{"valid_from", &listing.ValidFrom}, {"valid_through", &listing.ValidThrough},
	} {
		v := *f.value
		if v == nil {
			continue
		}
		parsed, ok := parseFlexibleDate(*v, listing.Year)
		if !ok {
			issues = append(issues, SourceIssue{Level: IssueField, Stage: StageNormalize, Code: IssueFieldUnstated,
				Merchant: listing.ObservedMerchant, Field: f.name, Detail: fmt.Sprintf("%q is not a YYYY-MM-DD date", *v)})
			*f.value = nil
			continue
		}
		if listing.Year == nil || parsed.Year() != *listing.Year || listing.StatedDates == nil ||
			!sourceDateStated(parsed, *listing.StatedDates) {
			remove(f.name, *v)
			*f.value = nil
			continue
		}
		norm := parsed.Format(time.DateOnly)
		*f.value = &norm
	}
	if listing.ValidFrom != nil && listing.ValidThrough != nil && *listing.ValidFrom > *listing.ValidThrough {
		remove("valid_from", *listing.ValidFrom)
		remove("valid_through", *listing.ValidThrough)
		listing.ValidFrom, listing.ValidThrough = nil, nil
	}
	return listing, issues
}

func parseFlexibleDate(raw string, year *int) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.DateOnly, s); err == nil {
		return parsed, true
	}
	if year == nil {
		return time.Time{}, false
	}
	for _, layout := range []string{"Jan 2", "Jan. 2", "January 2"} {
		if parsed, err := time.Parse(layout, s); err == nil {
			return time.Date(*year, parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC), true
		}
	}
	return time.Time{}, false
}

func sourceDateStated(date time.Time, text string) bool {
	containsToken := func(needle string) bool {
		lowerText, lowerNeedle := strings.ToLower(text), strings.ToLower(needle)
		for start := 0; start < len(lowerText); {
			index := strings.Index(lowerText[start:], lowerNeedle)
			if index < 0 {
				return false
			}
			begin := start + index
			end := begin + len(lowerNeedle)
			left := begin == 0 || text[begin-1] < '0' || text[begin-1] > '9'
			right := end == len(text) || text[end] < '0' || text[end] > '9'
			if left && right {
				return true
			}
			start = end
		}
		return false
	}
	for _, format := range []string{time.DateOnly, "January 2", "Jan 2", "Jan. 2", "January 02", "2 January", "1/2/2006", "01/02/2006"} {
		if containsToken(date.Format(format)) {
			return true
		}
	}
	// Shorthand ranges like "Nov. 10 and 11" or "from Nov. 8 through 11" state the month once and
	// follow it with a standalone day number.
	lower := strings.ToLower(text)
	hasMonth := strings.Contains(lower, strings.ToLower(date.Format("January"))) ||
		strings.Contains(lower, strings.ToLower(date.Format("Jan")))
	if hasMonth && containsToken(strconv.Itoa(date.Day())) {
		return true
	}
	return false
}

// isNoiseContainer skips non-editorial DOM subtrees such as user comment threads,
// sidebars, forms, and navigation so unverified comments are never extracted as offers.
func isNoiseContainer(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.Data {
	case "script", "style", "head", "template", "svg", "nav", "footer", "aside", "form", "noscript":
		return true
	}
	for _, attr := range n.Attr {
		val := strings.ToLower(strings.TrimSpace(attr.Val))
		switch attr.Key {
		case "role":
			if val == "complementary" || val == "navigation" || val == "contentinfo" {
				return true
			}
		case "id":
			if val == "comments" || val == "respond" || val == "disqus_thread" || val == "sidebar" {
				return true
			}
		case "class":
			for _, cls := range strings.Fields(val) {
				switch cls {
				case "comments", "comments-area", "comment-list", "comment-respond",
					"wp-block-comments", "wp-block-post-comments", "comment-body",
					"disqus_thread", "related-posts", "sidebar":
					return true
				}
			}
		}
	}
	return false
}

func visibleNodeText(doc *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if isNoiseContainer(node) {
			return
		}
		if node.Type == html.TextNode {
			out.WriteString(node.Data)
		}
		block := false
		if node.Type == html.ElementNode {
			switch node.Data {
			case "div", "p", "br", "li", "h1", "h2", "h3", "h4", "section", "article", "tr", "td", "th":
				block = true
				out.WriteByte(' ')
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if block {
			out.WriteByte(' ')
		}
	}
	walk(doc)
	return strings.Join(strings.Fields(out.String()), " ")
}

func splitAtSentenceBoundary(text string, maxLen int, maxChunks int) []string {
	if maxLen < 1000 {
		maxLen = 1000
	}
	var out []string
	rem := strings.TrimSpace(text)
	for len(rem) > maxLen && len(out) < maxChunks {
		cut := strings.LastIndex(rem[:maxLen], ". ")
		if cut < maxLen/2 {
			cut = strings.LastIndex(rem[:maxLen], " ")
		}
		if cut <= 0 {
			cut = maxLen
		} else {
			cut++
		}
		out = append(out, strings.TrimSpace(rem[:cut]))
		rem = strings.TrimSpace(rem[cut:])
	}
	if rem != "" && len(out) < maxChunks {
		out = append(out, rem)
	}
	return out
}

func normalizeMerchant(name string) string {
	// Apostrophes separate letters only typographically. Other punctuation separates words.
	var text strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r == '\'' || r == '’' || r == '‘' || r == 'ʼ':
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			text.WriteRune(r)
		default:
			text.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(text.String()), " ")
}
