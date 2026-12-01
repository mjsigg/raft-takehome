package ingest

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/db"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

// From an area scan, through promoting an offer on the shop's website, to a mapped deal.
func TestScannedShopLocationReachesThePromotedDeal(t *testing.T) {
	databaseURL := os.Getenv("RAFT_SOURCE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set RAFT_SOURCE_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, databaseURL, config.DatabaseConfig{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	stamp := time.Now().UnixNano()
	chicago := deals.Coords{Lat: 41.8781, Lon: -87.6298}
	year := 2026
	var documents []string
	// Other tests expect to see only their own pages.
	defer func() {
		for _, id := range documents {
			if _, err := pool.Exec(context.Background(), `DELETE FROM source_documents WHERE id = $1::uuid`, id); err != nil {
				t.Error(err)
			}
		}
	}()

	promote := func(name, page, scope string) PromotedDeal {
		t.Helper()
		c := SourceCandidate{State: CandidateIncomplete, Citations: &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b2"}}}
		c.Listing.ObservedListing = ObservedListing{ObservedMerchant: name, OfferSummary: "Free coffee", Year: &year}
		c.Evidence.Excerpt = name + "\nFree coffee."
		now := time.Now().UTC()
		doc, err := recordSourceCheck(ctx, pool, page, SourceDocument{CanonicalURL: page, OriginalURL: page, Publisher: "shop",
			FirstSeenAt: now, LastCheckedAt: now, Outcome: SourceCandidates, ContentHash: "h", CleanedText: name + " Free coffee.",
			Blocks:     []Block{{ID: "b1", Kind: BlockHeading, Text: name}, {ID: "b2", Kind: BlockParagraph, Headings: []BlockID{"b1"}, Text: "Free coffee."}},
			Candidates: []SourceCandidate{c}, Issues: []SourceIssue{}})
		if err != nil {
			t.Fatal(err)
		}
		documents = append(documents, doc.ID)
		in := PromoteInput{SourceDocumentID: doc.ID, Scope: scope, Category: "food_drink", Year: year}
		// Promoting twice must update the one deal.
		var deal PromotedDeal
		for range 2 {
			if deal, err = PromoteCandidate(ctx, pool, in); err != nil {
				t.Fatalf("promote %s: %v", name, err)
			}
		}
		return deal
	}
	scan := func(name, site string, at deals.Coords) {
		t.Helper()
		if err := SaveScanLeads(ctx, pool, []LocalBusinessLead{{Name: name, WebsiteURL: site, Address: "1 Test St", Coords: at}}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query, business string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, query, business).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	local := fmt.Sprintf("Corner Cafe %d", stamp)
	// The scan's address differs in scheme, "www." and trailing slash from the checked page.
	scan(local, fmt.Sprintf("http://www.cafe-%d.example.com/", stamp), chicago)
	deal := promote(local, fmt.Sprintf("https://cafe-%d.example.com", stamp), "local")
	if deal.Location == nil || deal.Location.Coords != chicago || deal.Location.Metro != "" || deal.Listing.LocationID != nil {
		t.Fatalf("location = %+v, listing location = %v", deal.Location, deal.Listing.LocationID)
	}
	id := string(deal.Business.ID)
	if got := count(`SELECT count(*) FROM deal_listings WHERE business_id = $1`, id); got != 1 {
		t.Fatalf("listings = %d, want 1", got)
	}
	navigator, err := deals.ListNavigatorDeals(ctx, pool, "", deals.Year(year))
	if err != nil {
		t.Fatal(err)
	}
	mapped := 0
	for _, d := range navigator {
		if d.BusinessID == deal.Business.ID && d.Coords == chicago {
			mapped++
		}
	}
	if mapped != 1 {
		t.Fatalf("mapped rows = %d, want 1", mapped)
	}

	// A national offer, a different name, and two shops sharing a website get no location.
	chain := fmt.Sprintf("Chain Cafe %d", stamp)
	scan(chain, fmt.Sprintf("https://chain-%d.example.com", stamp), chicago)
	other := fmt.Sprintf("Other Name %d", stamp)
	scan(fmt.Sprintf("Unrelated Shop %d", stamp), fmt.Sprintf("https://other-%d.example.com", stamp), chicago)
	twin := fmt.Sprintf("Twin Cafe %d", stamp)
	scan(twin, fmt.Sprintf("https://twin-%d.example.com", stamp), chicago)
	scan(twin, fmt.Sprintf("https://twin-%d.example.com", stamp), deals.Coords{Lat: 41.9, Lon: -87.7})
	for name, tc := range map[string]struct{ site, scope string }{
		chain: {"chain", "national_franchise"}, other: {"other", "local"}, twin: {"twin", "local"},
	} {
		got := promote(name, fmt.Sprintf("https://%s-%d.example.com", tc.site, stamp), tc.scope)
		if got.Location != nil || count(`SELECT count(*) FROM locations WHERE business_id = $1`, string(got.Business.ID)) != 0 {
			t.Fatalf("%s got a location: %+v", name, got.Location)
		}
	}
}

func TestSavedBranchesAnswerOnlyNearbyRecentSearches(t *testing.T) {
	databaseURL := os.Getenv("RAFT_SOURCE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set RAFT_SOURCE_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, databaseURL, config.DatabaseConfig{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	found, missing := fmt.Sprintf("Found Brand %d", stamp), fmt.Sprintf("Missing Brand %d", stamp)
	names := []string{found, missing}
	start := deals.Coords{Lat: 41.8755, Lon: -87.6244}
	branch := Branch{Name: found, Address: "2 Test St", OpeningHours: "24/7", HoursChecked: true, Coords: deals.Coords{Lat: 41.88, Lon: -87.63}}
	if err := SaveBranchSearch(ctx, pool, start, names, map[string]Branch{found: branch}); err != nil {
		t.Fatal(err)
	}
	check := func(label string, from deals.Coords, wantFound, wantSearched int) {
		t.Helper()
		got, searched, err := SavedBranches(ctx, pool, from, 25_000, names)
		if err != nil || len(got) != wantFound || len(searched) != wantSearched {
			t.Fatalf("%s: found=%v searched=%v err=%v", label, got, searched, err)
		}
		if wantFound == 1 && (got[found].Coords != branch.Coords || got[found].RetrievedAt.IsZero()) {
			t.Fatalf("%s: %+v", label, got[found])
		}
	}
	check("same start", start, 1, 2)
	check("within 25 km but beyond the search reuse distance", deals.Coords{Lat: 41.95, Lon: -87.65}, 1, 0)
	// Saved without its hours being asked for: still usable, but looked up again.
	if _, err := pool.Exec(ctx, `UPDATE found_places SET hours_checked = false`); err != nil {
		t.Fatal(err)
	}
	check("hours never asked for", start, 1, 1)
	// A later lookup whose hours request failed keeps the saved hours.
	failed := branch
	failed.OpeningHours, failed.HoursChecked = "", false
	if err := SaveBranchSearch(ctx, pool, start, names, map[string]Branch{found: failed}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := SavedBranches(ctx, pool, start, 25_000, names); err != nil || got[found].OpeningHours != "24/7" {
		t.Fatalf("hours were erased: %+v %v", got, err)
	}
	if err := SaveBranchSearch(ctx, pool, start, names, map[string]Branch{found: branch}); err != nil {
		t.Fatal(err)
	}
	check("another city", deals.Coords{Lat: 29.42, Lon: -98.49}, 0, 0)
	if _, err := pool.Exec(ctx, `UPDATE place_searches SET searched_at = now() - interval '31 days';
		UPDATE found_places SET retrieved_at = now() - interval '31 days'`); err != nil {
		t.Fatal(err)
	}
	check("expired", start, 0, 0)
}
