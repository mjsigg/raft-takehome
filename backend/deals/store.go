package deals

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// UpsertBusiness inserts a business or updates its display metadata on conflict.
func UpsertBusiness(ctx context.Context, pool *pgxpool.Pool, b Business) error {
	const query = `
		INSERT INTO businesses (id, name, scope, category, website_url, socials)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO UPDATE SET
			name        = EXCLUDED.name,
			scope       = EXCLUDED.scope,
			category    = EXCLUDED.category,
			website_url = EXCLUDED.website_url,
			socials     = EXCLUDED.socials,
			updated_at  = now()`

	_, err := pool.Exec(ctx, query, b.ID, b.Name, b.Scope, b.Category, b.WebsiteURL, b.Socials)
	if err != nil {
		return fmt.Errorf("deals.UpsertBusiness(%s): %w", b.ID, err)
	}
	return nil
}

// ListBusinesses returns all tracked businesses ordered by name.
func ListBusinesses(ctx context.Context, pool *pgxpool.Pool) ([]Business, error) {
	const query = `
		SELECT id, name, scope, category, website_url, socials, created_at, updated_at
		FROM businesses
		ORDER BY name`

	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("deals.ListBusinesses: %w", err)
	}
	defer rows.Close()

	var results []Business
	for rows.Next() {
		var (
			idRaw, name, scopeRaw, catRaw, website string
			socials                                Socials
			b                                      Business
		)
		if err := rows.Scan(
			&idRaw, &name, &scopeRaw, &catRaw, &website, &socials, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("deals.ListBusinesses scan: %w", err)
		}
		id, err := ParseBusinessID(idRaw)
		if err != nil {
			return nil, err
		}
		scope, err := ParseScope(scopeRaw)
		if err != nil {
			return nil, err
		}
		cat, err := ParseCategory(catRaw)
		if err != nil {
			return nil, err
		}
		b.ID = id
		b.Name = name
		b.Scope = scope
		b.Category = cat
		b.WebsiteURL = website
		b.Socials = socials
		results = append(results, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("deals.ListBusinesses rows: %w", err)
	}
	return results, nil
}

// UpsertLocation inserts a physical location and returns its canonical UUID.
func UpsertLocation(ctx context.Context, pool *pgxpool.Pool, loc Location) (string, error) {
	const query = `
		INSERT INTO locations (business_id, metro, address, city, state, lat, lon, phone)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (business_id, metro, address) DO UPDATE SET
			city       = EXCLUDED.city,
			state      = EXCLUDED.state,
			lat        = EXCLUDED.lat,
			lon        = EXCLUDED.lon,
			phone      = EXCLUDED.phone,
			updated_at = now()
		RETURNING id::text`

	var id string
	err := pool.QueryRow(ctx, query,
		loc.BusinessID,
		loc.Metro,
		loc.Address,
		loc.City,
		loc.State,
		loc.Coords.Lat,
		loc.Coords.Lon,
		loc.Phone,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("deals.UpsertLocation(%s, %s): %w", loc.BusinessID, loc.Address, err)
	}
	return id, nil
}

// UpsertListing inserts or updates a deal listing (either chain-wide or location-specific).
func UpsertListing(ctx context.Context, pool *pgxpool.Pool, l Listing) (string, error) {
	var id string
	var err error
	if l.LocationID == nil {
		const query = `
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
			RETURNING id::text`

		err = pool.QueryRow(ctx, query,
			l.BusinessID, l.Year, l.OfferSummary,
			l.TimeWindow, l.Fulfillment, l.IDRequired, l.HoursNote, l.Status,
			l.AIVerified, l.HumanVerified, l.OfferKey,
		).Scan(&id)
	} else {
		const query = `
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
			RETURNING id::text`

		err = pool.QueryRow(ctx, query,
			l.BusinessID, *l.LocationID, l.Year, l.OfferSummary,
			l.TimeWindow, l.Fulfillment, l.IDRequired, l.HoursNote, l.Status,
			l.AIVerified, l.HumanVerified, l.OfferKey,
		).Scan(&id)
	}
	if err != nil {
		return "", fmt.Errorf("deals.UpsertListing(%s, %d): %w", l.BusinessID, l.Year, err)
	}
	return id, nil
}

// ListNavigatorDeals returns deals for a year, optionally filtered to a single metro.
// Pass an empty MetroID ("") to query nationwide across all metros.
func ListNavigatorDeals(ctx context.Context, pool *pgxpool.Pool, metro MetroID, year Year) ([]NavigatorDeal, error) {
	const query = `
		SELECT
			d.id::text,
			COALESCE(l.id::text, ''),
			b.id,
			b.name,
			b.scope,
			b.category,
			b.website_url,
			b.socials,
			COALESCE(l.metro, ''),
			COALESCE(l.address, ''),
			COALESCE(l.city, ''),
			COALESCE(l.state, ''),
			COALESCE(l.phone, ''),
			COALESCE(l.lat, 0),
			COALESCE(l.lon, 0),
			d.year,
			d.offer_summary,
			d.time_window,
			d.fulfillment,
			d.id_required,
			d.hours_note,
			d.status,
			d.ai_verified,
			d.human_verified,
			d.human_override,
			COALESCE(ev.evidence_url, ''),
			COALESCE(ev.source_name, '')
		FROM deal_listings d
		JOIN businesses b ON b.id = d.business_id
		LEFT JOIN locations l
		  ON l.business_id = b.id
		 AND (d.location_id IS NULL OR d.location_id = l.id)
		LEFT JOIN LATERAL (
			SELECT se.evidence_url, se.source_name
			FROM source_evidence se
			WHERE se.deal_listing_id = d.id AND se.evidence_url <> ''
			ORDER BY se.observed_at DESC
			LIMIT 1
		) ev ON true
		WHERE d.year = $2
		  AND ($1 = '' OR l.metro = $1 OR (l.id IS NULL AND b.scope = 'national_franchise'))
		ORDER BY b.name, COALESCE(l.address, ''), d.offer_summary`

	rows, err := pool.Query(ctx, query, metro, year)
	if err != nil {
		return nil, fmt.Errorf("deals.ListNavigatorDeals(%s, %d): %w", metro, year, err)
	}
	defer rows.Close()

	var results []NavigatorDeal
	for rows.Next() {
		var (
			listingID, locID, bizIDRaw, bizName, scopeRaw, catRaw, websiteURL string
			socials                                                           Socials
			rowMetro, addr, city, state, phone                                string
			lat, lon                                                          float64
			rowYear                                                           int
			summary, windowRaw, fulfillRaw, idReqRaw, hours, st               string
			aiVerified, humanVerified                                         bool
			override                                                          *Override
			evidenceURL, sourceName                                           string
		)
		if err := rows.Scan(
			&listingID, &locID, &bizIDRaw, &bizName, &scopeRaw, &catRaw, &websiteURL, &socials,
			&rowMetro, &addr, &city, &state, &phone, &lat, &lon,
			&rowYear, &summary, &windowRaw, &fulfillRaw, &idReqRaw, &hours, &st,
			&aiVerified, &humanVerified, &override, &evidenceURL, &sourceName,
		); err != nil {
			return nil, fmt.Errorf("deals.ListNavigatorDeals scan: %w", err)
		}

		bizID, err := ParseBusinessID(bizIDRaw)
		if err != nil {
			return nil, err
		}
		scope, err := ParseScope(scopeRaw)
		if err != nil {
			return nil, err
		}
		cat, err := ParseCategory(catRaw)
		if err != nil {
			return nil, err
		}
		var metroID MetroID
		if rowMetro != "" {
			parsedMetro, err := ParseMetro(rowMetro)
			if err != nil {
				return nil, err
			}
			metroID = parsedMetro.ID
		}
		var coords Coords
		if lat != 0 || lon != 0 {
			parsedCoords, err := ParseCoords(lat, lon)
			if err != nil {
				return nil, err
			}
			coords = parsedCoords
		}
		parsedYear, err := ParseYear(rowYear)
		if err != nil {
			return nil, err
		}
		window, err := ParseTimeWindow(windowRaw)
		if err != nil {
			return nil, err
		}
		fulfill, err := ParseFulfillment(fulfillRaw)
		if err != nil {
			return nil, err
		}
		idProof, err := ParseIDProof(idReqRaw)
		if err != nil {
			return nil, err
		}
		status, err := ParseListingStatus(st)
		if err != nil {
			return nil, err
		}

		results = append(results, NavigatorDeal{
			ListingID:     listingID,
			LocationID:    locID,
			BusinessID:    bizID,
			BusinessName:  bizName,
			Scope:         scope,
			Category:      cat,
			WebsiteURL:    websiteURL,
			Socials:       socials,
			Metro:         metroID,
			Address:       addr,
			City:          city,
			State:         state,
			Phone:         phone,
			Coords:        coords,
			Year:          parsedYear,
			OfferSummary:  summary,
			TimeWindow:    window,
			Fulfillment:   fulfill,
			IDRequired:    idProof,
			HoursNote:     hours,
			Status:        status,
			AIVerified:    aiVerified,
			HumanVerified: humanVerified,
			HumanOverride: override,
			EvidenceURL:   evidenceURL,
			SourceName:    sourceName,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("deals.ListNavigatorDeals rows: %w", err)
	}
	return results, nil
}

// ListPlannerBusinesses aggregates multi-year participation per business.
// Pass an empty MetroID ("") to aggregate nationwide across all metros.
func ListPlannerBusinesses(ctx context.Context, pool *pgxpool.Pool, metro MetroID) ([]PlannerBusiness, error) {
	const query = `
		SELECT
			b.id,
			b.name,
			b.scope,
			b.category,
			COUNT(DISTINCT l.id) AS location_count,
			COUNT(DISTINCT d.year) FILTER (WHERE d.status = 'active') AS years_active,
			COALESCE(ARRAY_AGG(DISTINCT d.year ORDER BY d.year) FILTER (WHERE d.status = 'active'), '{}') AS active_years,
			COALESCE(MAX(d.year) FILTER (WHERE d.status = 'active'), 0) AS last_active_year
		FROM businesses b
		JOIN locations l ON l.business_id = b.id
		LEFT JOIN deal_listings d
		  ON d.business_id = b.id
		 AND (d.location_id IS NULL OR d.location_id = l.id)
		WHERE ($1 = '' OR l.metro = $1)
		GROUP BY b.id
		ORDER BY years_active DESC, b.name`

	rows, err := pool.Query(ctx, query, metro)
	if err != nil {
		return nil, fmt.Errorf("deals.ListPlannerBusinesses(%s): %w", metro, err)
	}
	defer rows.Close()

	var results []PlannerBusiness
	for rows.Next() {
		var (
			bizIDRaw, bizName, scopeRaw, catRaw string
			locCount, yearsActive, lastYear     int
			activeYears                         []int
		)
		if err := rows.Scan(
			&bizIDRaw, &bizName, &scopeRaw, &catRaw,
			&locCount, &yearsActive, &activeYears, &lastYear,
		); err != nil {
			return nil, fmt.Errorf("deals.ListPlannerBusinesses scan: %w", err)
		}

		bizID, err := ParseBusinessID(bizIDRaw)
		if err != nil {
			return nil, err
		}
		scope, err := ParseScope(scopeRaw)
		if err != nil {
			return nil, err
		}
		cat, err := ParseCategory(catRaw)
		if err != nil {
			return nil, err
		}

		results = append(results, PlannerBusiness{
			BusinessID:     bizID,
			BusinessName:   bizName,
			Scope:          scope,
			Category:       cat,
			LocationCount:  locCount,
			YearsActive:    yearsActive,
			ActiveYears:    activeYears,
			LastActiveYear: lastYear,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("deals.ListPlannerBusinesses rows: %w", err)
	}
	return results, nil
}

// SaveTriageDecision persists a human-in-the-loop triage decision and updates
// the underlying deal_listing status when approved, flagged, or rejected.
func SaveTriageDecision(ctx context.Context, pool *pgxpool.Pool, d TriageDecision) (string, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("deals.SaveTriageDecision begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	const insertSQL = `
		INSERT INTO triage_decisions (deal_listing_id, action, override_grade, note, reviewer)
		VALUES ($1::uuid, $2, $3, $4, $5)
		RETURNING id::text`

	var id string
	if err := tx.QueryRow(ctx, insertSQL,
		d.DealListingID, d.Action, d.OverrideGrade, d.Note, d.Reviewer,
	).Scan(&id); err != nil {
		return "", fmt.Errorf("deals.SaveTriageDecision insert: %w", err)
	}

	var nextStatus ListingStatus
	switch d.Action {
	case TriageApprove:
		nextStatus = StatusActive
	case TriageFlagConflict:
		nextStatus = StatusConflicting
	case TriageReject:
		nextStatus = StatusRetracted
	}
	if nextStatus != "" {
		if _, err := tx.Exec(ctx,
			`UPDATE deal_listings SET status = $1, updated_at = now() WHERE id = $2::uuid`,
			nextStatus, d.DealListingID,
		); err != nil {
			return "", fmt.Errorf("deals.SaveTriageDecision update listing status: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("deals.SaveTriageDecision commit: %w", err)
	}
	return id, nil
}
