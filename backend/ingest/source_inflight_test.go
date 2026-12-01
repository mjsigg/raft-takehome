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
)

// A second check of a page already being checked would pay for the model twice and race to
// save over the first.
func TestBeginSourceCheckRefusesPageAlreadyRunning(t *testing.T) {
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
	// Cleanups run last-in first, after defers, so this closes the pool once rows are removed.
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf("https://inflight-%d.example.com/offers", time.Now().UnixNano())
	target, err := ParsePublicSourceURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	begin := func() (string, error) {
		return beginSourceCheck(ctx, pool, target, raw, SourceOptions{}, time.Now().UTC())
	}

	// Other database tests expect only their own rows.
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM source_documents WHERE canonical_url = $1", target.String()); err != nil {
			t.Error(err)
		}
	})

	// Several requests at once, as from a double click or two tabs: exactly one may start.
	const attempts = 4
	results := make(chan error, attempts)
	ids := make(chan string, attempts)
	for range attempts {
		go func() {
			id, err := begin()
			if err == nil {
				ids <- id
			}
			results <- err
		}()
	}
	started := 0
	for range attempts {
		switch err := <-results; {
		case err == nil:
			started++
		case !errors.Is(err, ErrCheckInProgress):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if started != 1 {
		t.Fatalf("%d checks started, want exactly 1", started)
	}

	// Once the run is over, however it ended, the page can be checked again.
	if err := markSourceInterrupted(ctx, pool, <-ids); err != nil {
		t.Fatal(err)
	}
	if _, err := begin(); err != nil {
		t.Fatalf("a finished page could not be checked again: %v", err)
	}
}
