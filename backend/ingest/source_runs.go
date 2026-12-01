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
	var state RunState
	err = tx.QueryRow(ctx, `
		SELECT id::text, run_state FROM source_documents
		WHERE canonical_url = $1 OR $1 = ANY(submitted_urls)
		ORDER BY last_checked_at DESC, canonical_url
		LIMIT 1`, target.String()).Scan(&id, &state)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	// The registry lock is held, so two requests cannot both see an idle page.
	if err == nil && state == RunRunning {
		return "", ErrCheckInProgress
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

// parentHops returns unique, public depth-1 links for a source document in priority order:
// first merchant-scoped links on grounded candidates, then event-scoped (Veterans Day) links
// discovered in the page's blocks.
func parentHops(parent SourceDocument) []sourceHop {
	seen := map[string]bool{}
	if parent.CanonicalURL != "" {
		seen[parent.CanonicalURL] = true
	}
	links := candidateLinks(parent.Candidates, seen)
	links = append(links, eventLinks(parent.Blocks, seen)...)
	return links
}

// candidateLinks returns the unique, public depth-1 links on grounded candidates in page order.
func candidateLinks(candidates []SourceCandidate, seen map[string]bool) []sourceHop {
	var links []sourceHop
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

// eventLinks returns unique, public depth-1 links from page blocks that point to another
// Veterans Day deals/discounts page (e.g. a stub article linking to a full roundup).
// These run unscoped to a single merchant (merchant == "") and remain bounded by depth=1.
func eventLinks(blocks []Block, seen map[string]bool) []sourceHop {
	var links []sourceHop
	for _, b := range blocks {
		if len(b.Links) == 0 {
			continue
		}
		blockLower := strings.ToLower(b.Text)
		for _, l := range b.Links {
			parsed, err := ParsePublicSourceURL(l.Href)
			if err != nil || seen[parsed.String()] {
				continue
			}
			if isShareOrNavLink(parsed) {
				continue
			}
			if !isVeteransDayLink(parsed, l.Text, blockLower) {
				continue
			}
			seen[parsed.String()] = true
			links = append(links, sourceHop{target: parsed, merchant: ""})
		}
	}
	return links
}

func isShareOrNavLink(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.Path)
	for _, noise := range []string{"/sharer", "/share", "/submit", "/intent/", "/pin/create", "/author/", "/category/", "/tag/", "/tags/"} {
		if strings.Contains(path, noise) {
			return true
		}
	}
	switch host {
	case "facebook.com", "www.facebook.com", "twitter.com", "www.twitter.com", "x.com", "www.x.com",
		"reddit.com", "www.reddit.com", "linkedin.com", "www.linkedin.com",
		"pinterest.com", "www.pinterest.com", "tumblr.com", "www.tumblr.com", "vk.com", "www.vk.com":
		if strings.Contains(path, "share") || strings.Contains(path, "intent") || strings.Contains(path, "submit") {
			return true
		}
	}
	return false
}

func isVeteransDayLink(u *url.URL, anchorText, blockText string) bool {
	// Match URL path only (never query params, where share buttons embed page titles).
	path := strings.ToLower(u.Path)
	anchor := strings.ToLower(anchorText)
	for _, kw := range []string{"veterans-day", "veterans_day", "veteransday"} {
		if strings.Contains(path, kw) {
			return true
		}
	}
	if strings.Contains(anchor, "veterans day") || strings.Contains(anchor, "veterans-day") {
		return true
	}
	if strings.Contains(blockText, "veterans day") &&
		(strings.Contains(path, "discount") || strings.Contains(path, "deal") || strings.Contains(path, "free") || strings.Contains(path, "military")) {
		return true
	}
	return false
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

func sourceLinkStats(ctx context.Context, pool *pgxpool.Pool, parent SourceDocument) (LinkStats, error) {
	links := parentHops(parent)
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
	links := parentHops(parent)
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

// ErrCheckInProgress means this page already has a check running.
var ErrCheckInProgress = errors.New("this URL is already being checked")
