package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

type EvidenceRecord struct {
	BusinessID  string `json:"business_id"`
	Year        int    `json:"year"`
	SourceType  string `json:"source_type"`
	SourceName  string `json:"source_name"`
	EvidenceURL string `json:"evidence_url"`
	Excerpt     string `json:"excerpt"`
}

type LiveUpdateRecord struct {
	BusinessID  string `json:"business_id"`
	Metro       string `json:"metro"`
	UpdateType  string `json:"update_type"`
	WaitMinutes *int   `json:"wait_minutes,omitempty"`
	Note        string `json:"note"`
	ReportedBy  string `json:"reported_by"`
}

type rawSeedFile struct {
	Businesses  []deals.BusinessInput `json:"businesses"`
	Locations   []deals.LocationInput `json:"locations"`
	Listings    []deals.ListingInput  `json:"listings"`
	Evidence    []EvidenceRecord      `json:"evidence"`
	LiveUpdates []LiveUpdateRecord    `json:"live_updates"`
}

type ParsedEvidence struct {
	BusinessID deals.BusinessID
	Year       deals.Year
	Evidence   deals.Evidence
}

type ParsedLiveUpdate struct {
	BusinessID deals.BusinessID
	Metro      deals.MetroID
	Update     deals.LiveUpdate
}

// SeedDataset is the parsed, validated representation of a seed JSON file.
type SeedDataset struct {
	Businesses  []deals.Business
	Locations   []deals.Location
	Listings    []deals.Listing
	Evidence    []ParsedEvidence
	LiveUpdates []ParsedLiveUpdate
}

// SeedSummary reports how many records were loaded into Postgres.
type SeedSummary struct {
	Skipped     bool
	Businesses  int
	Locations   int
	Listings    int
	Evidence    int
	LiveUpdates int
}

// ParseSeedFile reads and validates every record through deals.Parse* constructors.
func ParseSeedFile(path string) (SeedDataset, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: read %q: %w", path, err)
	}

	var raw rawSeedFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: decode %q: %w", path, err)
	}

	out := SeedDataset{
		Businesses:  make([]deals.Business, 0, len(raw.Businesses)),
		Locations:   make([]deals.Location, 0, len(raw.Locations)),
		Listings:    make([]deals.Listing, 0, len(raw.Listings)),
		Evidence:    make([]ParsedEvidence, 0, len(raw.Evidence)),
		LiveUpdates: make([]ParsedLiveUpdate, 0, len(raw.LiveUpdates)),
	}

	for i, bIn := range raw.Businesses {
		b, err := deals.ParseBusiness(bIn)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: businesses[%d]: %w", i, err)
		}
		out.Businesses = append(out.Businesses, b)
	}

	for i, lIn := range raw.Locations {
		loc, err := deals.ParseLocation(lIn)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: locations[%d]: %w", i, err)
		}
		out.Locations = append(out.Locations, loc)
	}

	for i, dIn := range raw.Listings {
		listing, err := deals.ParseListing(dIn)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: listings[%d]: %w", i, err)
		}
		out.Listings = append(out.Listings, listing)
	}

	for i, evIn := range raw.Evidence {
		bizID, err := deals.ParseBusinessID(evIn.BusinessID)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: evidence[%d]: %w", i, err)
		}
		year, err := deals.ParseYear(evIn.Year)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: evidence[%d]: %w", i, err)
		}
		ev, err := deals.ParseEvidence(deals.EvidenceInput{
			SourceType:  evIn.SourceType,
			SourceName:  evIn.SourceName,
			EvidenceURL: evIn.EvidenceURL,
			Excerpt:     evIn.Excerpt,
		})
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: evidence[%d]: %w", i, err)
		}
		out.Evidence = append(out.Evidence, ParsedEvidence{BusinessID: bizID, Year: year, Evidence: ev})
	}

	for i, luIn := range raw.LiveUpdates {
		bizID, err := deals.ParseBusinessID(luIn.BusinessID)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: live_updates[%d]: %w", i, err)
		}
		metro, err := deals.ParseMetro(luIn.Metro)
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: live_updates[%d]: %w", i, err)
		}
		lu, err := deals.ParseLiveUpdate(deals.LiveUpdateInput{
			LocationID:  "pending",
			UpdateType:  luIn.UpdateType,
			WaitMinutes: luIn.WaitMinutes,
			Note:        luIn.Note,
			ReportedBy:  luIn.ReportedBy,
		})
		if err != nil {
			return SeedDataset{}, fmt.Errorf("ingest.ParseSeedFile: live_updates[%d]: %w", i, err)
		}
		out.LiveUpdates = append(out.LiveUpdates, ParsedLiveUpdate{BusinessID: bizID, Metro: metro.ID, Update: lu})
	}

	return out, nil
}

// LoadSeed parses path and seeds Postgres once when the businesses table is empty.
func LoadSeed(ctx context.Context, pool *pgxpool.Pool, path string) (SeedSummary, error) {
	var existing int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM businesses`).Scan(&existing); err != nil {
		return SeedSummary{}, fmt.Errorf("ingest.LoadSeed check existing: %w", err)
	}
	if existing > 0 {
		return SeedSummary{Skipped: true}, nil
	}

	ds, err := ParseSeedFile(path)
	if err != nil {
		return SeedSummary{}, err
	}

	var summary SeedSummary

	for _, b := range ds.Businesses {
		if err := deals.UpsertBusiness(ctx, pool, b); err != nil {
			return summary, err
		}
		summary.Businesses++
	}

	locKey := func(biz deals.BusinessID, metro deals.MetroID) string {
		return string(biz) + ":" + string(metro)
	}
	locationIDs := make(map[string]string, len(ds.Locations))
	for _, loc := range ds.Locations {
		id, err := deals.UpsertLocation(ctx, pool, loc)
		if err != nil {
			return summary, err
		}
		key := locKey(loc.BusinessID, loc.Metro)
		if _, exists := locationIDs[key]; !exists {
			locationIDs[key] = id
		}
		summary.Locations++
	}

	listKey := func(biz deals.BusinessID, year deals.Year) string {
		return fmt.Sprintf("%s:%d", biz, year)
	}
	listingIDs := make(map[string]string, len(ds.Listings))
	for _, l := range ds.Listings {
		id, err := deals.UpsertListing(ctx, pool, l)
		if err != nil {
			return summary, err
		}
		listingIDs[listKey(l.BusinessID, l.Year)] = id
		summary.Listings++
	}

	const upsertEvidenceSQL = `
		INSERT INTO source_evidence (deal_listing_id, source_type, source_name, evidence_url, excerpt)
		VALUES ($1::uuid, $2, $3, $4, $5)
		ON CONFLICT (deal_listing_id, source_type, source_name) DO UPDATE SET
			evidence_url = EXCLUDED.evidence_url,
			excerpt      = EXCLUDED.excerpt`

	for _, item := range ds.Evidence {
		listingID, ok := listingIDs[listKey(item.BusinessID, item.Year)]
		if !ok {
			continue
		}
		if _, err := pool.Exec(ctx, upsertEvidenceSQL,
			listingID,
			item.Evidence.SourceType,
			item.Evidence.SourceName,
			item.Evidence.EvidenceURL,
			item.Evidence.Excerpt,
		); err != nil {
			return summary, fmt.Errorf("ingest.LoadSeed evidence(%s): %w", item.BusinessID, err)
		}
		summary.Evidence++
	}

	const insertLiveSQL = `
		INSERT INTO live_updates (location_id, update_type, wait_minutes, note, reported_by)
		VALUES ($1::uuid, $2, $3, $4, $5)`

	for _, item := range ds.LiveUpdates {
		locID, ok := locationIDs[locKey(item.BusinessID, item.Metro)]
		if !ok {
			continue
		}
		if _, err := pool.Exec(ctx, insertLiveSQL,
			locID,
			item.Update.UpdateType,
			item.Update.WaitMinutes,
			item.Update.Note,
			item.Update.ReportedBy,
		); err != nil {
			return summary, fmt.Errorf("ingest.LoadSeed live_update(%s): %w", item.BusinessID, err)
		}
		summary.LiveUpdates++
	}

	return summary, nil
}
