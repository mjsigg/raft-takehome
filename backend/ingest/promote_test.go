package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/db"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

func promoteFixture(doc SourceDocument, c SourceCandidate, in PromoteInput) (PromotedDeal, error) {
	offer, err := ParsePromotable(doc, c, in, time.Now())
	if err != nil {
		return PromotedDeal{}, err
	}
	return buildDeal(doc, c, offer, in)
}

func TestParsePromotable(t *testing.T) {
	year := 2026
	blocks := []Block{{ID: "b1", Kind: BlockHeading, Text: "Denny's"}, {ID: "b2", Kind: BlockParagraph, Headings: []BlockID{"b1"}, Text: "Free Grand Slam."}}
	doc := SourceDocument{CanonicalURL: "https://p.example/", Publisher: "p.example", CleanedText: "Denny's Free Grand Slam.", Blocks: blocks}
	cited := SourceCandidate{State: CandidateIncomplete, Citations: &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b2"}}}
	cited.Listing.ObservedListing = ObservedListing{ObservedMerchant: "Denny's", OfferSummary: "Free meal", Year: &year}
	cited.Evidence.Excerpt = "Denny's\nFree Grand Slam."
	with := func(edit func(*SourceCandidate)) SourceCandidate { c := cited; edit(&c); return c }
	rejected := with(func(c *SourceCandidate) { c.State, c.Error = CandidateError, "bad" })

	for _, tc := range []struct {
		name string
		c    SourceCandidate
		in   PromoteInput
		kind string // "" when refused
		ai   bool
	}{
		{"grounded", cited, PromoteInput{}, "grounded", true},
		{"filling a missing field keeps it grounded", cited, PromoteInput{Category: "food_drink", HoursNote: "Nov. 11"}, "grounded", true},
		{"a new merchant without a reason", cited, PromoteInput{BusinessName: "Denny's Diner"}, "", false},
		{"a new merchant is the reviewer's claim", cited, PromoteInput{BusinessName: "Denny's Diner", OverrideReason: "sign says so", Username: "Sam"}, "human_override", false},
		{"rejected without a reason", rejected, PromoteInput{Username: "Sam"}, "", false},
		{"rejected without a username", rejected, PromoteInput{OverrideReason: "called the store"}, "", false},
		{"editing a rejected offer is not enough", rejected, PromoteInput{BusinessName: "Other"}, "", false},
		{"rejected with a reason and a username", rejected, PromoteInput{OverrideReason: "called the store", Username: "Sam"}, "human_override", false},
		{"overridden before", with(func(c *SourceCandidate) { c.Override = &deals.Override{Problem: "bad"} }), PromoteInput{}, "", false},
		{"missing block cannot be overridden", with(func(c *SourceCandidate) { c.Citations = &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b9"}} }), PromoteInput{OverrideReason: "x", Username: "Sam"}, "", false},
		{"altered text cannot be overridden", with(func(c *SourceCandidate) { c.Evidence.Excerpt = "Denny's\nFree car." }), PromoteInput{OverrideReason: "x", Username: "Sam"}, "", false},
		{"a saved quote without citations", with(func(c *SourceCandidate) { c.Citations = nil }), PromoteInput{OverrideReason: "x", Username: "Sam"}, "", false},
		{"no evidence cannot be overridden", with(func(c *SourceCandidate) {
			c.State, c.Error, c.Citations, c.Evidence.Excerpt = CandidateError, "bad", nil, ""
		}), PromoteInput{OverrideReason: "x", Username: "Sam"}, "", false},
		{"wrong merchant", with(func(c *SourceCandidate) { c.Listing.ObservedMerchant = "Arby's" }), PromoteInput{}, "", false},
		{"wrong merchant, vouched for", with(func(c *SourceCandidate) { c.Listing.ObservedMerchant = "Arby's" }), PromoteInput{OverrideReason: "new name", Username: "Sam"}, "human_override", false},
	} {
		tc.in.Scope = "national_franchise"
		offer, err := ParsePromotable(doc, tc.c, tc.in, time.Now())
		if tc.kind == "" {
			if !errors.Is(err, deals.ErrInvalidInput) {
				t.Errorf("%s: promoted (%v)", tc.name, err)
			}
			continue
		}
		if err != nil || offer.record().Kind != tc.kind {
			t.Errorf("%s: %+v, %v", tc.name, offer, err)
			continue
		}
		if tc.in.Category == "" {
			tc.in.Category = "food_drink"
		}
		deal, err := buildDeal(doc, tc.c, offer, tc.in)
		if err != nil || deal.Listing.AIVerified != tc.ai || deal.Evidence.Excerpt == "" {
			t.Errorf("%s: %+v, %v", tc.name, deal, err)
		}
	}
}

func TestBuildDealFromCandidate(t *testing.T) {
	year := 2026
	dates := "November 11, 2026"
	reqID := true
	proof := "Military ID or VA card"

	doc := SourceDocument{
		ID:           "11111111-1111-1111-1111-111111111111",
		CanonicalURL: "https://www.thealamo.org/veterans-day",
		Publisher:    "www.thealamo.org",
		Blocks:       []Block{{ID: "b1", Kind: BlockParagraph, Text: "The Alamo Exhibit offers free admission for veterans and active-duty military on November 11, 2026."}},
	}
	candidate := SourceCandidate{
		Citations: &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b1"}},
		Listing: SourceListing{
			ObservedListing: ObservedListing{
				ObservedMerchant: "The Alamo Exhibit",
				OfferSummary:     "Free admission for veterans and active-duty military",
				StatedDates:      &dates,
				Year:             &year,
				RequiresID:       &reqID,
				IDProof:          &proof,
			},
			Status: deals.StatusUnverified,
		},
		Evidence: deals.Evidence{
			SourceType:  deals.SourceAtypicalTip,
			SourceName:  "www.thealamo.org",
			EvidenceURL: doc.CanonicalURL,
			Excerpt:     "The Alamo Exhibit offers free admission for veterans and active-duty military on November 11, 2026.",
		},
	}

	bundle, err := promoteFixture(doc, candidate, PromoteInput{
		SourceDocumentID: doc.ID,
		CandidateIndex:   0,
		Scope:            "local",
		Category:         "attraction",
		Location: &PromoteLocationInput{
			Metro:   "san-antonio",
			Address: "300 Alamo Plaza",
			City:    "San Antonio",
			State:   "TX",
			Lat:     29.42576,
			Lon:     -98.48516,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bundle.Business.ID != "the-alamo-exhibit" {
		t.Fatalf("got business_id %q, want %q", bundle.Business.ID, "the-alamo-exhibit")
	}
	if bundle.Listing.Year != 2026 || bundle.Listing.Status != deals.StatusUnverified {
		t.Fatalf("unexpected listing: %+v", bundle.Listing)
	}
	if bundle.Listing.IDRequired != deals.IDProofMilitaryID {
		t.Fatalf("got id_required %q, want %q", bundle.Listing.IDRequired, deals.IDProofMilitaryID)
	}
	if bundle.Location == nil || bundle.Location.Metro != deals.MetroSanAntonio {
		t.Fatalf("unexpected location: %+v", bundle.Location)
	}
	if bundle.Evidence.EvidenceURL != doc.CanonicalURL || bundle.Evidence.Excerpt == "" {
		t.Fatalf("unexpected evidence: %+v", bundle.Evidence)
	}
}

func TestBuildDealFromCandidateRequiresYear(t *testing.T) {
	doc := SourceDocument{ID: "11111111-1111-1111-1111-111111111111", CanonicalURL: "https://example.com", Publisher: "example.com", Blocks: []Block{{ID: "b1", Kind: BlockParagraph, Text: "Example Cafe offers free coffee."}}}
	candidate := SourceCandidate{
		Citations: &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b1"}},
		Listing: SourceListing{
			ObservedListing: ObservedListing{
				ObservedMerchant: "Example Cafe",
				OfferSummary:     "Free coffee",
			},
			Status: deals.StatusUnverified,
		},
		Evidence: deals.Evidence{Excerpt: "Example Cafe offers free coffee."},
	}

	_, err := promoteFixture(doc, candidate, PromoteInput{
		SourceDocumentID: doc.ID,
		CandidateIndex:   0,
		Scope:            "local",
		Category:         "food_drink",
	})
	if !errors.Is(err, deals.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when year is missing, got %v", err)
	}
}

func TestPromotionFromSavedBlocks(t *testing.T) {
	databaseURL := os.Getenv("RAFT_SOURCE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set RAFT_SOURCE_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, databaseURL, config.DatabaseConfig{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	year := 2026
	good := SourceCandidate{State: CandidateIncomplete, Citations: &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b2"}}}
	good.Listing.ObservedListing = ObservedListing{ObservedMerchant: "Block Diner", OfferSummary: "Free meal", Year: &year}
	good.Evidence.Excerpt = "Block Diner\nFree Grand Slam."
	bad := SourceCandidate{State: CandidateError, Error: "no cited block"}
	bad.Listing.ObservedListing = ObservedListing{ObservedMerchant: "Ghost Diner", OfferSummary: "Free car", Year: &year}
	coffee := good
	coffee.Citations = &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b3"}}
	coffee.Listing.OfferSummary, coffee.Evidence.Excerpt = "Free coffee", "Block Diner\nFree coffee."
	doubted := good
	doubted.State, doubted.Error = CandidateError, "Jev doubts it"
	doubted.Listing.ObservedMerchant = "Doubted Diner"
	now := time.Now().UTC()
	url := fmt.Sprintf("https://blocks-%d.example.com/", now.UnixNano())
	doc, err := recordSourceCheck(ctx, pool, url, SourceDocument{CanonicalURL: url, OriginalURL: url, Publisher: "blocks.example.com",
		FirstSeenAt: now, LastCheckedAt: now, Outcome: SourceCandidates, ContentHash: "h", CleanedText: "Block Diner Free Grand Slam.",
		Blocks:     []Block{{ID: "b1", Kind: BlockHeading, Text: "Block Diner"}, {ID: "b2", Kind: BlockParagraph, Headings: []BlockID{"b1"}, Text: "Free Grand Slam."}, {ID: "b3", Kind: BlockParagraph, Headings: []BlockID{"b1"}, Text: "Free coffee."}},
		Candidates: []SourceCandidate{good, bad, coffee, doubted}, Issues: []SourceIssue{}})
	if err != nil {
		t.Fatal(err)
	}
	// Other tests expect to see only their own pages.
	defer func() {
		if _, err := pool.Exec(context.Background(), `DELETE FROM source_documents WHERE id = $1::uuid`, doc.ID); err != nil {
			t.Error(err)
		}
	}()
	// A later failed check keeps the candidates, so it must keep the blocks they cite.
	failed := doc
	failed.LastCheckedAt, failed.LastExtractedAt, failed.Outcome = now.Add(time.Minute), nil, SourceFetchFailed
	failed.Candidates, failed.Blocks, failed.CleanedText, failed.ContentHash = []SourceCandidate{}, nil, "", ""
	if _, err := recordSourceCheck(ctx, pool, url, failed); err != nil {
		t.Fatal(err)
	}
	in := PromoteInput{SourceDocumentID: doc.ID, Scope: "local", Category: "food_drink", Year: 2026}
	deal, err := PromoteCandidate(ctx, pool, in)
	if err != nil || deal.Promotion.Kind != "grounded" || !deal.Listing.AIVerified {
		t.Fatalf("grounded offer: %+v, %v", deal, err)
	}
	// A second offer on the same page is its own deal, and promoting it again updates it.
	in.CandidateIndex = 2
	for range 2 {
		if second, err := PromoteCandidate(ctx, pool, in); err != nil || second.Listing.ID == deal.Listing.ID {
			t.Fatalf("second offer: %+v, %v", second, err)
		}
	}
	var offers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deal_listings WHERE business_id = 'block-diner' AND year = 2026`).Scan(&offers); err != nil || offers != 2 {
		t.Fatalf("offers = %d, %v", offers, err)
	}
	// The same business on another page may be the same offer, so a person must say otherwise.
	elsewhere := doc
	elsewhere.CanonicalURL, elsewhere.OriginalURL = url+"2", url+"2"
	elsewhere.LastCheckedAt, elsewhere.LastExtractedAt, elsewhere.Outcome = now, nil, SourceCandidates
	elsewhere.Blocks = []Block{{ID: "b1", Kind: BlockHeading, Text: "Block Diner"}, {ID: "b2", Kind: BlockParagraph, Headings: []BlockID{"b1"}, Text: "A free meal."}}
	moved := good
	moved.Evidence.Excerpt, moved.Evidence.EvidenceURL = "Block Diner\nA free meal.", url+"2"
	elsewhere.Candidates = []SourceCandidate{moved}
	other, err := recordSourceCheck(ctx, pool, url+"2", elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec(context.Background(), `DELETE FROM source_documents WHERE id = $1::uuid`, other.ID); err != nil {
			t.Error(err)
		}
	}()
	again := PromoteInput{SourceDocumentID: other.ID, Scope: "local", Category: "food_drink", Year: 2026}
	if _, err := PromoteCandidate(ctx, pool, again); !errors.Is(err, deals.ErrInvalidInput) {
		t.Fatalf("a possible duplicate was added: %v", err)
	}
	again.AnotherOffer = true
	if _, err := PromoteCandidate(ctx, pool, again); err != nil {
		t.Fatal(err)
	}

	in.CandidateIndex = 1
	if _, err := PromoteCandidate(ctx, pool, in); !errors.Is(err, deals.ErrInvalidInput) {
		t.Fatalf("a rejected offer was promoted: %v", err)
	}
	in.OverrideReason, in.Username = "I called the store", "Sam"
	if _, err := PromoteCandidate(ctx, pool, in); !errors.Is(err, deals.ErrInvalidInput) {
		t.Fatalf("an offer with no evidence was overridden: %v", err)
	}
	in.CandidateIndex = 3
	deal, err = PromoteCandidate(ctx, pool, in)
	if err != nil || deal.Listing.AIVerified {
		t.Fatalf("override: %+v, %v", deal, err)
	}
	saved, err := deals.ListNavigatorDeals(ctx, pool, "", 2026)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range saved {
		if o := d.HumanOverride; d.ListingID == deal.Listing.ID &&
			(o == nil || o.Username != "Sam" || o.Reason != "I called the store" || o.Problem != "Jev doubts it" || time.Since(o.At) > time.Minute) {
			t.Fatalf("override was not saved: %+v", o)
		}
	}
}
