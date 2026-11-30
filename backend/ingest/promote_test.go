package ingest

import (
	"errors"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestBuildDealFromCandidate(t *testing.T) {
	year := 2026
	dates := "November 11, 2026"
	reqID := true
	proof := "Military ID or VA card"

	doc := SourceDocument{
		ID:           "11111111-1111-1111-1111-111111111111",
		CanonicalURL: "https://www.thealamo.org/veterans-day",
		Publisher:    "www.thealamo.org",
	}
	candidate := SourceCandidate{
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

	bundle, err := buildDealFromCandidate(doc, candidate, PromoteInput{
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
	doc := SourceDocument{ID: "11111111-1111-1111-1111-111111111111", CanonicalURL: "https://example.com", Publisher: "example.com"}
	candidate := SourceCandidate{
		Listing: SourceListing{
			ObservedListing: ObservedListing{
				ObservedMerchant: "Example Cafe",
				OfferSummary:     "Free coffee",
			},
			Status: deals.StatusUnverified,
		},
		Evidence: deals.Evidence{Excerpt: "Example Cafe offers free coffee."},
	}

	_, err := buildDealFromCandidate(doc, candidate, PromoteInput{
		SourceDocumentID: doc.ID,
		CandidateIndex:   0,
		Scope:            "local",
		Category:         "food_drink",
	})
	if !errors.Is(err, deals.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when year is missing, got %v", err)
	}
}
