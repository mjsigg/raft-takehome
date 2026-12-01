package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

var (
	ErrSourceNotFound    = errors.New("source document not found")
	ErrCandidateNotFound = errors.New("source candidate not found")
)

// PromoteLocationInput is optional reviewer-confirmed physical venue metadata.
// Omit when promoting a chain-wide or location-unspecified offer.
type PromoteLocationInput struct {
	Metro   string  `json:"metro"`
	Address string  `json:"address"`
	City    string  `json:"city"`
	State   string  `json:"state"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Phone   string  `json:"phone,omitempty"`
}

// PromoteInput carries the source document, candidate index, and reviewer-confirmed
// fields needed to promote a grounded SourceCandidate into canonical deals tables.
type PromoteInput struct {
	SourceDocumentID string                `json:"source_document_id"`
	CandidateIndex   int                   `json:"candidate_index"`
	BusinessID       string                `json:"business_id,omitempty"`
	BusinessName     string                `json:"business_name,omitempty"`
	OfferSummary     string                `json:"offer_summary,omitempty"`
	HoursNote        string                `json:"hours_note,omitempty"`
	IDRequired       string                `json:"id_required,omitempty"`
	Scope            string                `json:"scope"`
	Category         string                `json:"category"`
	WebsiteURL       string                `json:"website_url,omitempty"`
	Year             int                   `json:"year,omitempty"`
	TimeWindow       string                `json:"time_window,omitempty"`
	Fulfillment      string                `json:"fulfillment,omitempty"`
	Status           string                `json:"status,omitempty"`
	OverrideReason   string                `json:"override_reason,omitempty"`
	Username         string                `json:"-"`                       // set by the server
	AnotherOffer     bool                  `json:"another_offer,omitempty"` // the reviewer says it differs from this business's saved offers
	Location         *PromoteLocationInput `json:"location,omitempty"`
}

// PromotedDeal is the canonical deal bundle persisted by PromoteCandidate.
type PromotedDeal struct {
	SourceDocumentID string          `json:"source_document_id"`
	CandidateIndex   int             `json:"candidate_index"`
	Business         deals.Business  `json:"business"`
	Location         *deals.Location `json:"location,omitempty"`
	Listing          deals.Listing   `json:"listing"`
	Evidence         deals.Evidence  `json:"evidence"`
	LinkedEvidence   *LinkedEvidence `json:"linked_evidence,omitempty"`
	Promotion        PromotionRecord `json:"promotion"`

	anotherOffer bool
}

// PromoteCandidate runs the 3-phase promotion pipeline from a registered source
// document into canonical businesses, locations, deal_listings, and source_evidence.
func PromoteCandidate(ctx context.Context, pool *pgxpool.Pool, in PromoteInput) (PromotedDeal, error) {
	doc, candidate, err := loadSourceCandidate(ctx, pool, in)
	if err != nil {
		return PromotedDeal{}, err
	}
	offer, err := ParsePromotable(doc, candidate, in, time.Now())
	if err != nil {
		return PromotedDeal{}, err
	}
	bundle, err := buildDeal(doc, candidate, offer, in)
	if err != nil {
		return PromotedDeal{}, err
	}
	return savePromotedDeal(ctx, pool, doc, bundle)
}

// 1. Load the stored SourceDocument and select the requested SourceCandidate.
func loadSourceCandidate(ctx context.Context, pool *pgxpool.Pool, in PromoteInput) (SourceDocument, SourceCandidate, error) {
	id := strings.TrimSpace(in.SourceDocumentID)
	if id == "" {
		return SourceDocument{}, SourceCandidate{}, fmt.Errorf("%w: source_document_id is required", deals.ErrInvalidInput)
	}
	if in.CandidateIndex < 0 {
		return SourceDocument{}, SourceCandidate{}, fmt.Errorf("%w: candidate_index must be >= 0", deals.ErrInvalidInput)
	}

	var doc SourceDocument
	err := pool.QueryRow(ctx, `
		SELECT id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		       last_extracted_at, publisher_modified_at, extraction_method,
		       gate_provider, gate_confidence, gate_kind, outcome, candidates, cleaned_text, blocks
		FROM source_documents
		WHERE id = $1::uuid`, id,
	).Scan(
		&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher,
		&doc.FirstSeenAt, &doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt,
		&doc.Method, &doc.GateProvider, &doc.GateConfidence, &doc.GateKind,
		&doc.Outcome, &doc.Candidates, &doc.CleanedText, &doc.Blocks,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SourceDocument{}, SourceCandidate{}, fmt.Errorf("%w: %s", ErrSourceNotFound, id)
	}
	if err != nil {
		return SourceDocument{}, SourceCandidate{}, fmt.Errorf("ingest.loadSourceCandidate: %w", err)
	}
	if in.CandidateIndex >= len(doc.Candidates) {
		return SourceDocument{}, SourceCandidate{}, fmt.Errorf("%w: index %d out of range (%d candidates)", ErrCandidateNotFound, in.CandidateIndex, len(doc.Candidates))
	}
	return doc, doc.Candidates[in.CandidateIndex], nil
}

// 2. Pure transform: a promotable offer and the reviewer's fields become canonical deals structs.
func buildDeal(doc SourceDocument, candidate SourceCandidate, offer Promotable, in PromoteInput) (PromotedDeal, error) {
	var listed ObservedListing
	var excerpt string
	var override *deals.Override
	switch o := offer.(type) {
	case GroundedOffer:
		listed, excerpt = o.listing, o.excerpt
	case HumanOverride:
		listed, excerpt, override = o.listing, o.excerpt, &o.override
	default:
		return PromotedDeal{}, fmt.Errorf("%w: offer cannot be promoted", deals.ErrInvalidInput)
	}
	name := strings.TrimSpace(listed.ObservedMerchant)
	bizID := strings.TrimSpace(in.BusinessID)
	if bizID == "" {
		bizID = slugifyBusinessID(name)
	}
	business, err := deals.ParseBusiness(deals.BusinessInput{
		ID:         bizID,
		Name:       name,
		Scope:      in.Scope,
		Category:   in.Category,
		WebsiteURL: in.WebsiteURL,
	})
	if err != nil {
		return PromotedDeal{}, err
	}

	var location *deals.Location
	if in.Location != nil {
		loc, err := deals.ParseLocation(deals.LocationInput{
			BusinessID: string(business.ID),
			Metro:      in.Location.Metro,
			Address:    in.Location.Address,
			City:       in.Location.City,
			State:      in.Location.State,
			Lat:        in.Location.Lat,
			Lon:        in.Location.Lon,
			Phone:      in.Location.Phone,
		})
		if err != nil {
			return PromotedDeal{}, err
		}
		location = &loc
	}

	yearVal := in.Year
	if yearVal == 0 && candidate.Listing.Year != nil {
		yearVal = *candidate.Listing.Year
	}
	if yearVal == 0 {
		return PromotedDeal{}, fmt.Errorf("%w: year is required when not stated in source candidate", deals.ErrInvalidInput)
	}

	timeWindow := strings.TrimSpace(in.TimeWindow)
	if timeWindow == "" {
		timeWindow = string(deals.TimeWindowUnknown)
	}
	fulfillment := strings.TrimSpace(in.Fulfillment)
	if fulfillment == "" {
		fulfillment = string(deals.FulfillmentUnknown)
	}
	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = string(deals.StatusUnverified)
	}
	offerSummary := strings.TrimSpace(listed.OfferSummary)
	idRequired := inferIDProof(candidate.Listing.RequiresID, candidate.Listing.IDProof)
	if rawID := strings.TrimSpace(in.IDRequired); rawID != "" {
		parsedID, err := deals.ParseIDProof(rawID)
		if err != nil {
			return PromotedDeal{}, err
		}
		idRequired = parsedID
	}

	hoursNote := strings.TrimSpace(in.HoursNote)
	if hoursNote == "" && candidate.Listing.StatedDates != nil {
		hoursNote = strings.TrimSpace(*candidate.Listing.StatedDates)
	}
	listing, err := deals.ParseListing(deals.ListingInput{
		BusinessID:    string(business.ID),
		Year:          yearVal,
		OfferKey:      OfferKey(doc, candidate),
		OfferSummary:  offerSummary,
		TimeWindow:    timeWindow,
		Fulfillment:   fulfillment,
		IDRequired:    string(idRequired),
		HoursNote:     hoursNote,
		Status:        status,
		AIVerified:    override == nil,
		HumanVerified: true,
	})
	if err != nil {
		return PromotedDeal{}, err
	}

	listing.HumanOverride = override

	sourceType := candidate.Evidence.SourceType
	if sourceType == "" {
		sourceType = deals.SourceAtypicalTip
	}
	sourceName := strings.TrimSpace(candidate.Evidence.SourceName)
	if sourceName == "" {
		sourceName = doc.Publisher
	}
	evidenceURL := strings.TrimSpace(candidate.Evidence.EvidenceURL)
	if evidenceURL == "" {
		evidenceURL = doc.CanonicalURL
	}
	observedAt := candidate.Evidence.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	evidence := deals.Evidence{
		SourceType:  sourceType,
		SourceName:  sourceName,
		EvidenceURL: evidenceURL,
		Excerpt:     strings.TrimSpace(excerpt),
		ObservedAt:  observedAt,
	}
	if evidence.Excerpt == "" {
		return PromotedDeal{}, fmt.Errorf("%w: candidate evidence excerpt is required", deals.ErrInvalidInput)
	}

	record := offer.record()
	record.Warning = candidate.Warning
	return PromotedDeal{
		SourceDocumentID: doc.ID,
		CandidateIndex:   in.CandidateIndex,
		Business:         business,
		Location:         location,
		Listing:          listing,
		Evidence:         evidence,
		LinkedEvidence:   candidate.LinkedEvidence,
		Promotion:        record,
		anotherOffer:     in.AnotherOffer,
	}, nil
}

// 3. Persist Business, optional Location, Listing, and SourceEvidence atomically in one transaction.
func savePromotedDeal(ctx context.Context, pool *pgxpool.Pool, doc SourceDocument, bundle PromotedDeal) (PromotedDeal, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal begin: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		INSERT INTO businesses (id, name, scope, category, website_url, socials)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO UPDATE SET
			name        = EXCLUDED.name,
			scope       = EXCLUDED.scope,
			category    = EXCLUDED.category,
			website_url = CASE WHEN EXCLUDED.website_url <> '' THEN EXCLUDED.website_url ELSE businesses.website_url END,
			updated_at  = now()`,
		bundle.Business.ID, bundle.Business.Name, bundle.Business.Scope,
		bundle.Business.Category, bundle.Business.WebsiteURL, bundle.Business.Socials,
	); err != nil {
		return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal upsert business: %w", err)
	}

	if bundle.Location != nil {
		var locID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO locations (business_id, metro, address, city, state, lat, lon, phone)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (business_id, metro, address) DO UPDATE SET
				city       = EXCLUDED.city,
				state      = EXCLUDED.state,
				lat        = EXCLUDED.lat,
				lon        = EXCLUDED.lon,
				phone      = EXCLUDED.phone,
				updated_at = now()
			RETURNING id::text`,
			bundle.Location.BusinessID, bundle.Location.Metro, bundle.Location.Address,
			bundle.Location.City, bundle.Location.State,
			bundle.Location.Coords.Lat, bundle.Location.Coords.Lon, bundle.Location.Phone,
		).Scan(&locID); err != nil {
			return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal upsert location: %w", err)
		}
		bundle.Location.ID = locID
		bundle.Listing.LocationID = &locID
	}

	if err := checkSeparateOffer(ctx, tx, bundle); err != nil {
		return PromotedDeal{}, err
	}

	var listingID string
	if bundle.Listing.LocationID == nil {
		err = tx.QueryRow(ctx, `
			INSERT INTO deal_listings (
				business_id, location_id, year, offer_summary, offer_key,
				time_window, fulfillment, id_required, hours_note, status,
				ai_verified, human_verified
			)
			VALUES ($1, NULL, $2, $3, $11, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (business_id, year, offer_key) WHERE location_id IS NULL DO UPDATE SET
				offer_summary  = EXCLUDED.offer_summary,
				time_window    = EXCLUDED.time_window,
				fulfillment    = EXCLUDED.fulfillment,
				id_required    = EXCLUDED.id_required,
				hours_note     = EXCLUDED.hours_note,
				status         = EXCLUDED.status,
				ai_verified    = EXCLUDED.ai_verified,
				human_verified = EXCLUDED.human_verified,
				updated_at     = now()
			RETURNING id::text`,
			bundle.Listing.BusinessID, bundle.Listing.Year, bundle.Listing.OfferSummary,
			bundle.Listing.TimeWindow, bundle.Listing.Fulfillment,
			bundle.Listing.IDRequired, bundle.Listing.HoursNote, bundle.Listing.Status,
			bundle.Listing.AIVerified, bundle.Listing.HumanVerified, bundle.Listing.OfferKey,
		).Scan(&listingID)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO deal_listings (
				business_id, location_id, year, offer_summary, offer_key,
				time_window, fulfillment, id_required, hours_note, status,
				ai_verified, human_verified
			)
			VALUES ($1, $2::uuid, $3, $4, $12, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (business_id, location_id, year, offer_key) WHERE location_id IS NOT NULL DO UPDATE SET
				offer_summary  = EXCLUDED.offer_summary,
				time_window    = EXCLUDED.time_window,
				fulfillment    = EXCLUDED.fulfillment,
				id_required    = EXCLUDED.id_required,
				hours_note     = EXCLUDED.hours_note,
				status         = EXCLUDED.status,
				ai_verified    = EXCLUDED.ai_verified,
				human_verified = EXCLUDED.human_verified,
				updated_at     = now()
			RETURNING id::text`,
			bundle.Listing.BusinessID, *bundle.Listing.LocationID, bundle.Listing.Year,
			bundle.Listing.OfferSummary, bundle.Listing.TimeWindow, bundle.Listing.Fulfillment,
			bundle.Listing.IDRequired, bundle.Listing.HoursNote, bundle.Listing.Status,
			bundle.Listing.AIVerified, bundle.Listing.HumanVerified, bundle.Listing.OfferKey,
		).Scan(&listingID)
	}
	if err != nil {
		return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal upsert listing: %w", err)
	}
	bundle.Listing.ID = listingID
	if bundle.Location == nil {
		shop, err := scannedShopLocation(ctx, tx, bundle.SourceDocumentID, bundle.Business)
		if err != nil {
			return PromotedDeal{}, err
		}
		if shop != nil {
			if err := saveShopLocation(ctx, tx, shop); err != nil {
				return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal shop location: %w", err)
			}
			bundle.Location = shop
		}
	}
	bundle.Evidence.DealListingID = listingID
	if _, err := tx.Exec(ctx, `UPDATE deal_listings SET human_override = $2 WHERE id = $1::uuid`, listingID, bundle.Listing.HumanOverride); err != nil {
		return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal human override: %w", err)
	}

	rawPayload, _ := json.Marshal(struct {
		SourceDocumentID string `json:"source_document_id"`
		CandidateIndex   int    `json:"candidate_index"`
		PromotionRecord
	}{bundle.SourceDocumentID, bundle.CandidateIndex, bundle.Promotion})

	var evidenceID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO source_evidence (
			deal_listing_id, source_type, source_name, evidence_url, excerpt, raw_payload, observed_at
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::jsonb, $7)
		ON CONFLICT (deal_listing_id, source_type, source_name) DO UPDATE SET
			evidence_url = EXCLUDED.evidence_url,
			excerpt      = EXCLUDED.excerpt,
			raw_payload  = EXCLUDED.raw_payload,
			observed_at  = EXCLUDED.observed_at
		RETURNING id::text`,
		bundle.Evidence.DealListingID, bundle.Evidence.SourceType, bundle.Evidence.SourceName,
		bundle.Evidence.EvidenceURL, bundle.Evidence.Excerpt, string(rawPayload), bundle.Evidence.ObservedAt,
	).Scan(&evidenceID); err != nil {
		return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal upsert evidence: %w", err)
	}
	bundle.Evidence.ID = evidenceID

	// Save linked-page evidence alongside the primary page evidence when a resolved offer rests on both.
	if bundle.LinkedEvidence != nil && strings.TrimSpace(bundle.LinkedEvidence.URL) != "" && strings.TrimSpace(bundle.LinkedEvidence.Excerpt) != "" {
		linkedName := strings.TrimSpace(bundle.LinkedEvidence.URL)
		if parsed, uErr := url.Parse(linkedName); uErr == nil && parsed.Host != "" {
			linkedName = parsed.Host
		}
		linkedPayload, _ := json.Marshal(struct {
			SourceDocumentID string `json:"source_document_id"`
			CandidateIndex   int    `json:"candidate_index"`
			Kind             string `json:"kind"`
		}{bundle.SourceDocumentID, bundle.CandidateIndex, "linked_resolution_evidence"})
		if _, err := tx.Exec(ctx, `
			INSERT INTO source_evidence (
				deal_listing_id, source_type, source_name, evidence_url, excerpt, raw_payload, observed_at
			)
			VALUES ($1::uuid, $2, $3, $4, $5, $6::jsonb, $7)
			ON CONFLICT (deal_listing_id, source_type, source_name) DO UPDATE SET
				evidence_url = EXCLUDED.evidence_url,
				excerpt      = EXCLUDED.excerpt,
				raw_payload  = EXCLUDED.raw_payload,
				observed_at  = EXCLUDED.observed_at`,
			bundle.Listing.ID, deals.SourceOfficialBrand, linkedName,
			strings.TrimSpace(bundle.LinkedEvidence.URL), strings.TrimSpace(bundle.LinkedEvidence.Excerpt),
			string(linkedPayload), bundle.Evidence.ObservedAt,
		); err != nil {
			return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal upsert linked evidence: %w", err)
		}
	}

	// Mark the promoted candidate as resolved/complete in source_documents so fixed errors
	// leave the error bucket permanently.
	if bundle.CandidateIndex >= 0 && bundle.CandidateIndex < len(doc.Candidates) {
		c := doc.Candidates[bundle.CandidateIndex]
		c.State = CandidateComplete
		if bundle.Listing.HumanOverride != nil {
			c.Override = bundle.Listing.HumanOverride
		}
		c.Error = ""
		c.MissingFields = nil
		c.Listing.ObservedMerchant = bundle.Business.Name
		c.Listing.OfferSummary = bundle.Listing.OfferSummary
		scopeVal := bundle.Business.Scope
		catVal := bundle.Business.Category
		yearVal := int(bundle.Listing.Year)
		c.Listing.Scope = &scopeVal
		c.Listing.Category = &catVal
		c.Listing.Year = &yearVal
		if bundle.Listing.HoursNote != "" {
			h := bundle.Listing.HoursNote
			c.Listing.StatedDates = &h
		}
		doc.Candidates[bundle.CandidateIndex] = c
		if updatedJSON, mErr := json.Marshal(doc.Candidates); mErr == nil {
			if _, uErr := tx.Exec(ctx, `UPDATE source_documents SET candidates = $2::jsonb WHERE id = $1::uuid`,
				bundle.SourceDocumentID, string(updatedJSON),
			); uErr != nil {
				return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal update candidate state: %w", uErr)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return PromotedDeal{}, fmt.Errorf("ingest.savePromotedDeal commit: %w", err)
	}
	return bundle, nil
}

// OfferKey identifies an offer by the text of the blocks that state it, so checking the page
// again finds the same offer. Quotes vary between runs, so those offers share one key.
func OfferKey(doc SourceDocument, c SourceCandidate) string {
	if c.Citations == nil {
		return deals.MainOffer
	}
	text := citedText(Citations{Offer: c.Citations.Offer}, doc.Blocks)
	if text == "" {
		return deals.MainOffer
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// checkSeparateOffer allows a second offer from the same page. From another page it could be the
// same offer in other words, so the reviewer has to say it is not.
func checkSeparateOffer(ctx context.Context, tx pgx.Tx, bundle PromotedDeal) error {
	if bundle.Listing.OfferKey == deals.MainOffer || bundle.anotherOffer {
		return nil
	}
	var other string
	err := tx.QueryRow(ctx, `
		SELECT d.offer_summary FROM deal_listings d
		WHERE d.business_id = $1 AND d.year = $2 AND d.location_id IS NOT DISTINCT FROM $3::uuid
		  AND NOT EXISTS (SELECT 1 FROM deal_listings same WHERE same.business_id = $1 AND same.year = $2
		                  AND same.location_id IS NOT DISTINCT FROM $3::uuid AND same.offer_key = $4)
		  AND (d.offer_key = $5 OR NOT EXISTS (SELECT 1 FROM source_evidence e
		                  WHERE e.deal_listing_id = d.id AND e.evidence_url = $6))
		LIMIT 1`,
		bundle.Listing.BusinessID, bundle.Listing.Year, bundle.Listing.LocationID, bundle.Listing.OfferKey,
		deals.MainOffer, bundle.Evidence.EvidenceURL).Scan(&other)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ingest.checkSeparateOffer: %w", err)
	}
	return fmt.Errorf("%w: this business already has an offer that may be the same (%q); set another_offer to add this one too", deals.ErrInvalidInput, other)
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

// SlugifyBusinessID normalizes a merchant display name to its canonical business_id slug.
func SlugifyBusinessID(name string) string {
	return slugifyBusinessID(name)
}

func slugifyBusinessID(name string) string {
	slug := nonSlugChars.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	return strings.Trim(slug, "-")
}

func inferIDProof(requiresID *bool, rawProof *string) deals.IDProof {
	if rawProof != nil {
		p := strings.ToLower(strings.TrimSpace(*rawProof))
		switch {
		case strings.Contains(p, "dd-214"), strings.Contains(p, "dd214"):
			return deals.IDProofDD214
		case strings.Contains(p, "military id"):
			return deals.IDProofMilitaryID
		case strings.Contains(p, "va "):
			return deals.IDProofVACard
		case p != "":
			return deals.IDProofAnyProof
		}
	}
	if requiresID != nil && *requiresID {
		return deals.IDProofAnyProof
	}
	return deals.IDProofNoneStated
}
