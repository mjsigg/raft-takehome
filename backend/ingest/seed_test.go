package ingest_test

import (
	"os"
	"path/filepath"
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
