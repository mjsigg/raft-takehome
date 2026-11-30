package ingest

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// sourceRegistryLock serializes registry writes so URL aliases resolve consistently.
const sourceRegistryLock = 271982405

// beginSourceCheck records that a check is running before any outbound work starts.
// A known document keeps its last outcome and evidence; a new one starts as 'pending'.
func beginSourceCheck(ctx context.Context, pool *pgxpool.Pool, target *url.URL, original string, opts SourceOptions, startedAt time.Time) (string, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", sourceRegistryLock); err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM source_documents
		WHERE canonical_url = $1 OR $1 = ANY(submitted_urls)
		ORDER BY last_checked_at DESC, canonical_url
		LIMIT 1`, target.String()).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if err == nil {
		_, err = tx.Exec(ctx, `
			UPDATE source_documents SET run_state = $3, run_started_at = $2 WHERE id = $1::uuid`, id, startedAt, RunRunning)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO source_documents
				(canonical_url, original_url, submitted_urls, publisher, first_seen_at, last_checked_at,
				 extraction_method, outcome, run_state, run_started_at, parent_id, depth, focus_merchant)
			VALUES ($1, $2, ARRAY[$1::text], $3, $4, $4, '', $8, $9, $4,
			        (SELECT id FROM source_documents WHERE id::text = $5), $6, $7)
			RETURNING id::text`,
			target.String(), strings.TrimSpace(original), target.Hostname(), startedAt,
			opts.ParentID, opts.Depth, strings.TrimSpace(opts.FocusMerchant),
			SourcePending, RunRunning).Scan(&id)
	}
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func markSourceInterrupted(ctx context.Context, pool *pgxpool.Pool, id string) error {
	_, err := pool.Exec(ctx, `
		UPDATE source_documents SET run_state = $2
		WHERE id = $1::uuid AND run_state = $3`, id, RunInterrupted, RunRunning)
	return err
}

// InterruptStaleRuns marks runs left 'running' by a previous server process. The app runs as a
// single instance; if another instance is mid-run, its completed save resets the state to 'idle'.
func InterruptStaleRuns(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	tag, err := pool.Exec(ctx, `UPDATE source_documents SET run_state = $1 WHERE run_state = $2`, RunInterrupted, RunRunning)
	return tag.RowsAffected(), err
}

type sourceHop struct {
	target   *url.URL
	merchant string
}

// candidateLinks returns the unique, public depth-1 links on grounded candidates in page order.
func candidateLinks(parentURL string, candidates []SourceCandidate) []sourceHop {
	var links []sourceHop
	seen := map[string]bool{parentURL: true}
	for _, c := range candidates {
		if c.State == CandidateError || c.DetailURL == "" {
			continue
		}
		parsed, err := ParsePublicSourceURL(c.DetailURL)
		if err != nil || seen[parsed.String()] {
			continue
		}
		seen[parsed.String()] = true
		links = append(links, sourceHop{target: parsed, merchant: c.Listing.ObservedMerchant})
	}
	return links
}

type linkStatus struct {
	outcome SourceOutcome
	state   RunState
}

// followed reports whether a link's check reached a real outcome. A run that never finished,
// or had no extractor configured, has not answered whether the page has an offer.
func (st linkStatus) followed() bool {
	return st.outcome != SourcePending && st.outcome != SourceUnavailable
}

func loadLinkStatuses(ctx context.Context, pool *pgxpool.Pool, links []sourceHop) (map[string]linkStatus, error) {
	statuses := make(map[string]linkStatus)
	if len(links) == 0 {
		return statuses, nil
	}
	urls := make([]string, len(links))
	for i, l := range links {
		urls[i] = l.target.String()
	}
	rows, err := pool.Query(ctx, `
		SELECT u, d.outcome, d.run_state
		FROM source_documents d, unnest(d.submitted_urls || d.canonical_url) AS u
		WHERE u = ANY($1::text[])`, urls)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		var st linkStatus
		if err := rows.Scan(&u, &st.outcome, &st.state); err != nil {
			return nil, err
		}
		// The same URL can match a document twice, or an alias that never finished.
		if prev, ok := statuses[u]; !ok || !prev.followed() {
			statuses[u] = st
		}
	}
	return statuses, rows.Err()
}

func sourceLinkStats(ctx context.Context, pool *pgxpool.Pool, candidates []SourceCandidate) (LinkStats, error) {
	links := candidateLinks("", candidates)
	statuses, err := loadLinkStatuses(ctx, pool, links)
	if err != nil {
		return LinkStats{}, err
	}
	stats := LinkStats{Total: len(links)}
	for _, l := range links {
		st, ok := statuses[l.target.String()]
		if !ok || !st.followed() {
			continue
		}
		stats.Followed++
		if st.outcome == SourceFetchFailed || st.outcome == SourceExtractionFailed {
			stats.Failed++
		}
	}
	return stats, nil
}

// nextSourceHops picks the next links with no finished check. Links whose first run was
// interrupted are eligible again; links that failed are left for an explicit re-check.
func nextSourceHops(ctx context.Context, pool *pgxpool.Pool, parent SourceDocument, limit int) ([]sourceHop, error) {
	links := candidateLinks(parent.CanonicalURL, parent.Candidates)
	statuses, err := loadLinkStatuses(ctx, pool, links)
	if err != nil {
		return nil, err
	}
	var hops []sourceHop
	for _, l := range links {
		st, known := statuses[l.target.String()]
		if known && (st.followed() || st.state == RunRunning) {
			continue
		}
		hops = append(hops, l)
		if len(hops) == limit {
			break
		}
	}
	return hops, nil
}
