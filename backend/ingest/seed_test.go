package ingest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ingest"
)

func TestParseSeedFileRejectsInvalidJSON(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badPath, []byte(`{"businesses":[{"id":"BAD ID!"}]}`), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	if _, err := ingest.ParseSeedFile(badPath); err == nil {
		t.Fatalf("expected ParseSeedFile to reject invalid business_id")
	}
}

// The file reviewers see. It must load, cite a source for every record, and claim no review
// that did not happen.
func TestShippedStarterData(t *testing.T) {
	ds, err := ingest.ParseSeedFile("../../data/seed_deals.json")
	if err != nil {
		t.Fatalf("starter data does not parse: %v", err)
	}
	cited := map[string]bool{}
	for _, e := range ds.Evidence {
		if e.Evidence.EvidenceURL == "" || e.Evidence.Excerpt == "" || !strings.Contains(e.Evidence.SourceName, "starter data") {
			t.Errorf("%s %d: evidence needs a link, a quote and the starter data label", e.BusinessID, e.Year)
		}
		cited[fmt.Sprintf("%s:%d", e.BusinessID, e.Year)] = true
	}
	current := 0
	for _, l := range ds.Listings {
		if !cited[fmt.Sprintf("%s:%d", l.BusinessID, l.Year)] {
			t.Errorf("%s %d has no source", l.BusinessID, l.Year)
		}
		if l.AIVerified || l.HumanVerified {
			t.Errorf("%s %d claims a verification", l.BusinessID, l.Year)
		}
		if l.Year == 2026 {
			current++
		}
	}
	if current < 12 || len(ds.LiveUpdates) != 0 {
		t.Errorf("2026 offers = %d, live updates = %d", current, len(ds.LiveUpdates))
	}
}
