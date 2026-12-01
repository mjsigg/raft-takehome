package deals

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PastOffer is one saved offer of a business, in the planned year or earlier.
type PastOffer struct {
	Year       int           `json:"year"`
	Offer      string        `json:"offer"`
	Status     ListingStatus `json:"status"`
	SourceURL  string        `json:"source_url"`
	SourceName string        `json:"source_name"`
}

// PastOffers returns, for each listing, its business's saved offers up to that listing's
// year, newest first. Retracted offers are left out.
func PastOffers(ctx context.Context, pool *pgxpool.Pool, listingIDs []string) (map[string][]PastOffer, error) {
	rows, err := pool.Query(ctx, `
		SELECT t.id::text, h.year, h.offer_summary, h.status, COALESCE(ev.evidence_url, ''), COALESCE(ev.source_name, '')
		FROM deal_listings t
		JOIN deal_listings h ON h.business_id = t.business_id AND h.year <= t.year AND h.status <> 'retracted'
		LEFT JOIN LATERAL (
			SELECT se.evidence_url, se.source_name FROM source_evidence se
			WHERE se.deal_listing_id = h.id AND se.evidence_url <> ''
			ORDER BY se.observed_at DESC LIMIT 1
		) ev ON true
		WHERE t.id = ANY($1::uuid[])
		ORDER BY t.id, h.year DESC, h.offer_summary`, listingIDs)
	if err != nil {
		return nil, fmt.Errorf("deals.PastOffers: %w", err)
	}
	defer rows.Close()
	found := map[string][]PastOffer{}
	for rows.Next() {
		var id, status string
		var o PastOffer
		if err := rows.Scan(&id, &o.Year, &o.Offer, &status, &o.SourceURL, &o.SourceName); err != nil {
			return nil, fmt.Errorf("deals.PastOffers scan: %w", err)
		}
		if o.Status, err = ParseListingStatus(status); err != nil {
			return nil, err
		}
		found[id] = append(found[id], o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("deals.PastOffers rows: %w", err)
	}
	return found, nil
}
