package ingest

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/db"
)

func TestSourceDocumentRegistry(t *testing.T) {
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
	model, err := os.ReadFile("testdata/source-model-example.json")
	if err != nil {
		t.Fatal(err)
	}
	const canonical = "https://publisher.example/document"
	doc := SourceDocument{CanonicalURL: canonical, OriginalURL: canonical + "#original", Publisher: "publisher.example"}
	_, blocks := parseBlocks(t, "<main><p>Example Café offers veterans a complimentary coffee on November 11, 2026 at participating cafés. Proof of service is required.</p></main>")
	candidates, _, err := extractCitedCandidates(ctx, sourceFixtureExtractor(func(_ context.Context, _, text string, _ json.RawMessage) (json.RawMessage, error) {
		return citing(model, text), nil
	}), blocks, doc, SourceOptions{Limits: testLimits})
	if err != nil {
		t.Fatal(err)
	}

	doc.FirstSeenAt = time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	doc.LastCheckedAt = doc.FirstSeenAt.Add(time.Second)
	doc.LastExtractedAt = &doc.LastCheckedAt
	doc.Outcome = SourceCandidates
	doc.Method = "claude"
	doc.Candidates = candidates
	first, err := recordSourceCheck(ctx, pool, canonical, doc)
	if err != nil || first.LastExtractedAt == nil || len(first.Candidates) != 1 {
		t.Fatalf("initial source check did not persist evidence: %+v, %v", first, err)
	}

	retry := doc
	retry.OriginalURL = canonical + "#retry"
	retry.LastCheckedAt = doc.LastCheckedAt.Add(time.Minute)
	retry.LastExtractedAt = nil
	retry.Candidates = make([]SourceCandidate, 0)
	retry.Method = ""
	retry.Outcome = SourceFetchFailed
	second, err := recordSourceCheck(ctx, pool, canonical, retry)
	if err != nil || second.Outcome != SourceFetchFailed || second.ID != first.ID ||
		second.OriginalURL != first.OriginalURL || !second.FirstSeenAt.Equal(first.FirstSeenAt) ||
		second.LastExtractedAt == nil || !second.LastExtractedAt.Equal(*first.LastExtractedAt) ||
		len(second.Candidates) != 1 || !second.LastCheckedAt.After(first.LastCheckedAt) {
		t.Fatalf("retry discarded source identity, timestamps, or evidence: %+v, %v", second, err)
	}
	docs, err := ListSourceDocuments(ctx, pool, testLimits.RecentDocuments)
	if err != nil || len(docs) != 1 || docs[0].ID != first.ID {
		t.Fatalf("expected one document: %+v, %v", docs, err)
	}
}
