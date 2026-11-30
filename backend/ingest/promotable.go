package ingest

import (
	"fmt"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// Promotable is what may become a deal: a GroundedOffer or a HumanOverride. Both are built only
// by ParsePromotable, so savePromotedDeal cannot be handed a rejected draft.
type Promotable interface{ record() PromotionRecord }

// GroundedOffer passed the page checks again when it was promoted.
type GroundedOffer struct {
	listing ObservedListing
	excerpt string
	changes []FieldChange
}

// HumanOverride is an offer the checks doubted and a person vouched for. Its evidence is still on
// the page; only the judgment is the person's. It never counts as verified by AI.
type HumanOverride struct {
	listing  ObservedListing
	excerpt  string
	override deals.Override
	changes  []FieldChange
}

// FieldChange is computed from the saved draft, not claimed by the caller.
type FieldChange struct {
	Field string `json:"field"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

// PromotionRecord is saved with the evidence.
type PromotionRecord struct {
	Kind     string          `json:"kind"` // grounded | human_override
	Override *deals.Override `json:"human_override,omitempty"`
	Changes  []FieldChange   `json:"changes,omitempty"`
	Warning  string          `json:"warning,omitempty"` // what the reviewer was shown
}

func (g GroundedOffer) record() PromotionRecord {
	return PromotionRecord{Kind: "grounded", Changes: g.changes}
}

func (h HumanOverride) record() PromotionRecord {
	return PromotionRecord{Kind: "human_override", Override: &h.override, Changes: h.changes}
}

// ParsePromotable checks a saved candidate against its saved page instead of trusting its state.
// Evidence that is not on the page can never be promoted. Anything else the checks doubt, and any
// change to the merchant or offer, needs a username and a reason.
func ParsePromotable(doc SourceDocument, c SourceCandidate, in PromoteInput, now time.Time) (Promotable, error) {
	excerpt, err := evidenceOnPage(doc, c)
	if err != nil {
		return nil, fmt.Errorf("%w: %v, so this offer cannot be promoted or overridden", deals.ErrInvalidInput, err)
	}

	listing := c.Listing.ObservedListing
	changes := reviewerChanges(listing, in)
	if name := strings.TrimSpace(in.BusinessName); name != "" {
		listing.ObservedMerchant = name
	}
	if summary := strings.TrimSpace(in.OfferSummary); summary != "" {
		listing.OfferSummary = summary
	}
	problem := doubt(doc, c)
	if problem == "" && (listing.ObservedMerchant != c.Listing.ObservedMerchant || listing.OfferSummary != c.Listing.OfferSummary) {
		problem = "the reviewer changed the merchant or offer"
	}
	if problem == "" {
		return GroundedOffer{listing: listing, excerpt: excerpt, changes: changes}, nil
	}
	override, err := deals.ParseOverride(in.OverrideReason, in.Username, problem, now)
	if err != nil {
		return nil, fmt.Errorf("%w; the checks say: %s", err, problem)
	}
	return HumanOverride{listing: listing, excerpt: excerpt, override: override, changes: changes}, nil
}

// evidenceOnPage returns the evidence in the page's own words.
func evidenceOnPage(doc SourceDocument, c SourceCandidate) (string, error) {
	if c.Citations == nil {
		return "", fmt.Errorf("it cites no page blocks (check the page again)")
	}
	if text := citedText(*c.Citations, doc.Blocks); text != "" && text == c.Evidence.Excerpt {
		return text, nil
	}
	return "", fmt.Errorf("its cited blocks do not match the saved page")
}

// doubt is why the checks would not pass this offer on their own, or "".
func doubt(doc SourceDocument, c SourceCandidate) string {
	if c.Override != nil {
		return c.Override.Problem // vouched for once; promoting it again still needs a person
	}
	if c.State == CandidateError {
		return c.Error
	}
	byID := make(map[BlockID]Block, len(doc.Blocks))
	for _, b := range doc.Blocks {
		byID[b.ID] = b
	}
	if !tiesMerchant(c.Listing.ObservedMerchant, *c.Citations, byID, doc) {
		return fmt.Sprintf("no cited block ties the offer to %q", c.Listing.ObservedMerchant)
	}
	return ""
}

func reviewerChanges(l ObservedListing, in PromoteInput) []FieldChange {
	var out []FieldChange
	add := func(field, old, new string) {
		if new = strings.TrimSpace(new); new != "" && new != old {
			out = append(out, FieldChange{field, old, new})
		}
	}
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	add("observed_merchant", l.ObservedMerchant, in.BusinessName)
	add("offer_summary", l.OfferSummary, in.OfferSummary)
	add("stated_dates", text(l.StatedDates), in.HoursNote)
	if in.Year != 0 && (l.Year == nil || *l.Year != in.Year) {
		old := ""
		if l.Year != nil {
			old = fmt.Sprint(*l.Year)
		}
		add("year", old, fmt.Sprint(in.Year))
	}
	if l.Scope == nil || string(*l.Scope) != in.Scope {
		old := ""
		if l.Scope != nil {
			old = string(*l.Scope)
		}
		add("scope", old, in.Scope)
	}
	if l.Category == nil || string(*l.Category) != in.Category {
		old := ""
		if l.Category != nil {
			old = string(*l.Category)
		}
		add("category", old, in.Category)
	}
	return out
}
