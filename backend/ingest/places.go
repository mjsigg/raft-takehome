package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// PlaceOrigin says which lookup returned a saved place.
type PlaceOrigin string

const (
	PlaceFromShopScan   PlaceOrigin = "shop_scan"
	PlaceFromNameSearch PlaceOrigin = "name_search"
)

const (
	// Saved places and searches older than this are looked up again.
	placeMaxAge = 30 * 24 * time.Hour
	// A search answers for a new start this close to where it was made. Farther away, the
	// nearest branch may differ.
	searchReuseMeters = 2_000
	// A shop farther than this from every supported metro is saved without one.
	metroRadiusMiles = 40
)

// FoundPlace is a place OpenStreetMap returned.
type FoundPlace struct {
	Name         string
	Address      string
	Phone        string
	OpeningHours string
	HoursChecked bool
	WebsiteURL   string
	Coords       deals.Coords
}

// placeKey is how a business name and a place name are compared.
func placeKey(name string) string { return nameKey(searchName(name)) }

func savePlaces(ctx context.Context, tx pgx.Tx, origin PlaceOrigin, places []FoundPlace) error {
	for _, p := range places {
		key := placeKey(p.Name)
		if key == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO found_places (origin, name_key, name, lat, lon, address, phone, opening_hours, website_url, hours_checked)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (origin, name_key, lat, lon) DO UPDATE SET
				name = EXCLUDED.name, address = EXCLUDED.address, phone = EXCLUDED.phone,
				website_url = EXCLUDED.website_url, retrieved_at = now(),
				-- A failed hours request must not erase hours already saved.
				opening_hours = CASE WHEN EXCLUDED.hours_checked THEN EXCLUDED.opening_hours ELSE found_places.opening_hours END,
				hours_checked = found_places.hours_checked OR EXCLUDED.hours_checked`,
			origin, key, p.Name, p.Coords.Lat, p.Coords.Lon, p.Address, p.Phone, p.OpeningHours, p.WebsiteURL, p.HoursChecked); err != nil {
			return fmt.Errorf("ingest.savePlaces: %w", err)
		}
	}
	return nil
}

// SaveScanLeads keeps the shops an area scan returned, so a deal promoted from a shop's
// website can be given the shop's location.
func SaveScanLeads(ctx context.Context, pool *pgxpool.Pool, leads []LocalBusinessLead) error {
	places := make([]FoundPlace, 0, len(leads))
	for _, l := range leads {
		places = append(places, FoundPlace{Name: l.Name, Address: l.Address, Phone: l.Phone,
			OpeningHours: l.OpeningHours, HoursChecked: true, WebsiteURL: l.WebsiteURL, Coords: l.Coords})
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return savePlaces(ctx, tx, PlaceFromShopScan, places) })
}

// SaveBranchSearch keeps what a successful search found, and that these names were searched.
func SaveBranchSearch(ctx context.Context, pool *pgxpool.Pool, start deals.Coords, businesses []string, found map[string]Branch) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, business := range businesses {
			key := placeKey(business)
			if key == "" {
				continue
			}
			if branch, ok := found[business]; ok {
				// Saved under the searched name, which can be shorter than the place's name.
				place := FoundPlace{Name: business, Address: branch.Address, OpeningHours: branch.OpeningHours, HoursChecked: branch.HoursChecked, Coords: branch.Coords}
				if err := savePlaces(ctx, tx, PlaceFromNameSearch, []FoundPlace{place}); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO place_searches (name_key, lat, lon) VALUES ($1, $2, $3)
				ON CONFLICT (name_key, lat, lon) DO UPDATE SET searched_at = now()`, key, start.Lat, start.Lon); err != nil {
				return fmt.Errorf("ingest.SaveBranchSearch: %w", err)
			}
		}
		return nil
	})
}

// SavedBranches returns the nearest saved place within radiusMeters of start for each
// business. searched holds the businesses a recent search from about here already answers
// for, whether or not it found anything.
func SavedBranches(ctx context.Context, pool *pgxpool.Pool, start deals.Coords, radiusMeters int, businesses []string) (found map[string]Branch, searched map[string]bool, err error) {
	found, searched = map[string]Branch{}, map[string]bool{}
	byKey := map[string][]string{}
	keys := make([]string, 0, len(businesses))
	for _, business := range businesses {
		if key := placeKey(business); key != "" {
			byKey[key] = append(byKey[key], business)
			keys = append(keys, key)
		}
	}
	since := time.Now().Add(-placeMaxAge)
	within := func(c deals.Coords, meters int) bool {
		return deals.DistanceMiles(start, c)*1609.344 <= float64(meters)
	}

	rows, err := pool.Query(ctx, `
		SELECT name_key, name, address, opening_hours, hours_checked, lat, lon, retrieved_at
		FROM found_places WHERE name_key = ANY($1) AND retrieved_at >= $2`, keys, since)
	if err != nil {
		return nil, nil, fmt.Errorf("ingest.SavedBranches places: %w", err)
	}
	defer rows.Close()
	nearest := map[string]float64{}
	for rows.Next() {
		var key string
		var b Branch
		if err := rows.Scan(&key, &b.Name, &b.Address, &b.OpeningHours, &b.HoursChecked, &b.Coords.Lat, &b.Coords.Lon, &b.RetrievedAt); err != nil {
			return nil, nil, fmt.Errorf("ingest.SavedBranches place: %w", err)
		}
		if !within(b.Coords, radiusMeters) {
			continue
		}
		distance := deals.DistanceMiles(start, b.Coords)
		for _, business := range byKey[key] {
			if current, ok := nearest[business]; !ok || distance < current {
				nearest[business], found[business] = distance, b
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("ingest.SavedBranches places: %w", err)
	}

	searches, err := pool.Query(ctx, `SELECT name_key, lat, lon FROM place_searches WHERE name_key = ANY($1) AND searched_at >= $2`, keys, since)
	if err != nil {
		return nil, nil, fmt.Errorf("ingest.SavedBranches searches: %w", err)
	}
	defer searches.Close()
	for searches.Next() {
		var key string
		var at deals.Coords
		if err := searches.Scan(&key, &at.Lat, &at.Lon); err != nil {
			return nil, nil, fmt.Errorf("ingest.SavedBranches search: %w", err)
		}
		if within(at, searchReuseMeters) {
			for _, business := range byKey[key] {
				// A saved place whose hours were never asked for is looked up again.
				if branch, ok := found[business]; ok && !branch.HoursChecked {
					continue
				}
				searched[business] = true
			}
		}
	}
	return found, searched, searches.Err()
}

// siteKey compares web addresses without scheme, "www.", query or a trailing slash.
func siteKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Host), "www.") + strings.TrimRight(u.EscapedPath(), "/")
}

// scannedShopLocation finds the scanned shop a local offer came from: the page, or the page
// that linked to it, is the shop's website and the merchant has the shop's name. Anything but
// exactly one such place is no match, so a location is never guessed.
func scannedShopLocation(ctx context.Context, tx pgx.Tx, documentID string, business deals.Business) (*deals.Location, error) {
	if business.Scope != deals.ScopeLocal {
		return nil, nil
	}
	var pages []string
	err := tx.QueryRow(ctx, `
		SELECT ARRAY(
			SELECT unnest(ARRAY[s.canonical_url, s.original_url] || s.submitted_urls)
			FROM source_documents s
			WHERE s.id = d.id OR s.id = d.parent_id)
		FROM source_documents d WHERE d.id = $1::uuid`, documentID).Scan(&pages)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ingest.scannedShopLocation pages: %w", err)
	}
	sites := map[string]bool{}
	for _, page := range pages {
		if key := siteKey(page); key != "" {
			sites[key] = true
		}
	}

	rows, err := tx.Query(ctx, `
		SELECT address, phone, website_url, lat, lon FROM found_places
		WHERE origin = $1 AND name_key = $2`, PlaceFromShopScan, placeKey(business.Name))
	if err != nil {
		return nil, fmt.Errorf("ingest.scannedShopLocation shops: %w", err)
	}
	defer rows.Close()
	var matches []deals.Location
	for rows.Next() {
		var website string
		loc := deals.Location{BusinessID: business.ID}
		if err := rows.Scan(&loc.Address, &loc.Phone, &website, &loc.Coords.Lat, &loc.Coords.Lon); err != nil {
			return nil, fmt.Errorf("ingest.scannedShopLocation shop: %w", err)
		}
		if sites[siteKey(website)] {
			matches = append(matches, loc)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ingest.scannedShopLocation shops: %w", err)
	}
	if len(matches) != 1 {
		return nil, nil
	}
	loc := matches[0]
	for _, m := range deals.AllMetros() {
		if deals.DistanceMiles(m.Coords, loc.Coords) <= metroRadiusMiles {
			loc.Metro = m.ID
		}
	}
	return &loc, nil
}

// saveShopLocation records the business's location. The listing is left without a location of
// its own, so promoting the same offer again updates it rather than adding a second one.
func saveShopLocation(ctx context.Context, tx pgx.Tx, loc *deals.Location) error {
	return tx.QueryRow(ctx, `
		INSERT INTO locations (business_id, metro, address, city, state, lat, lon, phone)
		VALUES ($1, $2, $3, '', '', $4, $5, $6)
		ON CONFLICT (business_id, metro, address) DO UPDATE SET
			lat = EXCLUDED.lat, lon = EXCLUDED.lon, updated_at = now()
		RETURNING id::text`,
		loc.BusinessID, loc.Metro, loc.Address, loc.Coords.Lat, loc.Coords.Lon, loc.Phone).Scan(&loc.ID)
}
