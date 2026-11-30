package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"golang.org/x/net/html"
)

type SourceOutcome string

const (
	// SourcePending means the check has not reached an outcome yet.
	SourcePending          SourceOutcome = "pending"
	SourceFetchFailed      SourceOutcome = "fetch_failed"
	SourceUnsupported      SourceOutcome = "unsupported"
	SourceIrrelevant       SourceOutcome = "irrelevant"
	SourceUnavailable      SourceOutcome = "extraction_unavailable"
	SourceExtractionFailed SourceOutcome = "extraction_failed"
	SourceNoCandidates     SourceOutcome = "no_candidates"
	SourceCandidates       SourceOutcome = "candidates_produced"
)

// RunState tracks whether a check is in flight, separately from the last known outcome.
type RunState string

const (
	RunIdle        RunState = "idle"
	RunRunning     RunState = "running"
	RunInterrupted RunState = "interrupted"
)

// Stage names one step in a run's event stream.
type Stage string

const (
	StageVerifyURL     Stage = "verify_url"
	StageExtract       Stage = "extract"
	StageVerifyContent Stage = "verify_content"
	StageNormalize     Stage = "normalize"
	StageDone          Stage = "done"
	StageLinks         Stage = "links"
	StageError         Stage = "error"
)

type StageState string

const (
	StageRunning StageState = "running"
	StageOK      StageState = "ok"
	StageWarn    StageState = "warn"
	StageFail    StageState = "fail"
)

// StageEvent reports live per-stage progress during CheckPublicSource.
type StageEvent struct {
	Stage     Stage           `json:"stage"`
	State     StageState      `json:"state"`
	Summary   string          `json:"summary"`
	Source    string          `json:"source,omitempty"`
	Depth     int             `json:"depth,omitempty"`
	URL       string          `json:"url,omitempty"`
	ParentID  string          `json:"parent_id,omitempty"`
	ElapsedMs int64           `json:"elapsed_ms,omitempty"`
	Document  *SourceDocument `json:"document,omitempty"`
}

type SourceDocument struct {
	ID                  string            `json:"id"`
	CanonicalURL        string            `json:"canonical_url"`
	OriginalURL         string            `json:"original_url"`
	Publisher           string            `json:"publisher"`
	FirstSeenAt         time.Time         `json:"first_seen_at"`
	LastCheckedAt       time.Time         `json:"last_checked_at"`
	LastExtractedAt     *time.Time        `json:"last_extracted_at"`
	PublisherModifiedAt *time.Time        `json:"publisher_modified_at"`
	Method              string            `json:"extraction_method"`
	GateProvider        ai.Provider       `json:"gate_provider,omitempty"`
	GateConfidence      *float64          `json:"gate_confidence,omitempty"`
	GateKind            string            `json:"gate_kind,omitempty"`
	Override            *deals.Override   `json:"human_override,omitempty"` // of the page check
	ContentHash         string            `json:"content_hash,omitempty"`
	ContentBytes        int               `json:"content_bytes,omitempty"`
	TextPreview         string            `json:"text_preview,omitempty"`
	CleanedText         string            `json:"-"`
	Blocks              []Block           `json:"-"` // what Candidates cite
	LastError           string            `json:"last_error,omitempty"`
	Outcome             SourceOutcome     `json:"outcome"`
	Candidates          []SourceCandidate `json:"candidates"`
	Issues              []SourceIssue     `json:"issues"`
	RunState            RunState          `json:"run_state"`
	RunStartedAt        *time.Time        `json:"run_started_at,omitempty"`
	ParentID            string            `json:"parent_id,omitempty"`
	Depth               int               `json:"depth"`
	FocusMerchant       string            `json:"focus_merchant,omitempty"`
	// NormalizePrompt is the exact System 2 prompt for this document, including any merchant focus.
	NormalizePrompt string     `json:"normalize_prompt,omitempty"`
	Links           *LinkStats `json:"links,omitempty"`
	Coverage        *Coverage  `json:"coverage,omitempty"`

	runRowID string
}

// LinkStats summarizes how many of a page's depth-1 candidate links have been checked.
type LinkStats struct {
	Total    int `json:"total"`
	Followed int `json:"followed"`
	Failed   int `json:"failed"`
}

// maxRecursiveDepth is a structural rule, not a tunable: children never spawn children.
const maxRecursiveDepth = 1

// SourceLimits are the operational bounds on source runs, set in config/app.yaml.
type SourceLimits struct {
	RunTimeout       time.Duration
	ChildRunTimeout  time.Duration
	SaveTimeout      time.Duration
	WriteGrace       time.Duration
	Heartbeat        time.Duration
	MaxConcurrent    int
	ChildLinksPerRun int
	RecentDocuments  int
	ChunkMaxChars    int
	ChunkConcurrency int
	MaxChunks        int
	Resolve          ResolveLimits
	Fetch            FetchLimits
	Overpass         OverpassLimits
}

// ResolveLimits bounds one ResolveOffers request.
type ResolveLimits struct {
	MaxOffers      int
	Concurrency    int
	LinkedMaxChars int
}

// FetchLimits bounds outbound public page fetches.
type FetchLimits struct {
	Timeout               time.Duration
	DialTimeout           time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	MaxRedirects          int
	MaxHeaderBytes        int64
	MaxPageBytes          int64
	MaxCaptionBytes       int64
}

// OverpassLimits holds the endpoints to try in order and bounds each attempt.
type OverpassLimits struct {
	BaseURLs         []string
	Timeout          time.Duration
	MaxResponseBytes int64
}

// TotalTimeout is the longest a scan can take if every endpoint times out.
func (l OverpassLimits) TotalTimeout() time.Duration {
	return time.Duration(len(l.BaseURLs)) * l.Timeout
}

// SourceLimitsFromConfig expects values already checked by config.Load.
func SourceLimitsFromConfig(cfg config.IngestConfig) SourceLimits {
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	return SourceLimits{
		RunTimeout:       seconds(cfg.RunTimeoutSeconds),
		ChildRunTimeout:  seconds(cfg.ChildRunTimeoutSeconds),
		SaveTimeout:      seconds(cfg.SaveTimeoutSeconds),
		WriteGrace:       seconds(cfg.WriteGraceSeconds),
		Heartbeat:        seconds(cfg.HeartbeatSeconds),
		MaxConcurrent:    cfg.MaxConcurrentRuns,
		ChildLinksPerRun: cfg.ChildLinksPerRun,
		RecentDocuments:  cfg.RecentDocuments,
		ChunkMaxChars:    cfg.ChunkMaxChars,
		ChunkConcurrency: cfg.ChunkConcurrency,
		MaxChunks:        cfg.MaxChunks,
		Resolve: ResolveLimits{
			MaxOffers:      cfg.Resolve.MaxOffers,
			Concurrency:    cfg.Resolve.Concurrency,
			LinkedMaxChars: cfg.Resolve.LinkedMaxChars,
		},
		Fetch: FetchLimits{
			Timeout:               seconds(cfg.Fetch.TimeoutSeconds),
			DialTimeout:           seconds(cfg.Fetch.DialTimeoutSeconds),
			TLSHandshakeTimeout:   seconds(cfg.Fetch.TLSHandshakeTimeoutSeconds),
			ResponseHeaderTimeout: seconds(cfg.Fetch.ResponseHeaderTimeoutSeconds),
			MaxRedirects:          cfg.Fetch.MaxRedirects,
			MaxHeaderBytes:        cfg.Fetch.MaxHeaderBytes,
			MaxPageBytes:          cfg.Fetch.MaxPageBytes,
			MaxCaptionBytes:       cfg.Fetch.MaxCaptionBytes,
		},
		Overpass: OverpassLimits{
			BaseURLs:         cfg.Overpass.BaseURLs,
			Timeout:          seconds(cfg.Overpass.TimeoutSeconds),
			MaxResponseBytes: cfg.Overpass.MaxResponseBytes,
		},
	}
}

// CheckPublicSourceStream runs one source check and, at depth 0, its bounded depth-1 hops.
// Every started run ends as a recorded outcome, or as run_state 'interrupted' when the
// submitter disconnects or the server stops before the check finishes.
func CheckPublicSourceStream(ctx context.Context, pool *pgxpool.Pool, target *url.URL, original string, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int, opts SourceOptions, onEvent func(StageEvent)) (SourceDocument, error) {
	budget := opts.Limits.RunTimeout
	if opts.Depth > 0 {
		budget = opts.Limits.ChildRunTimeout
	}
	ctx, cancelRun := context.WithTimeout(ctx, budget)
	defer cancelRun()

	emit := func(ev StageEvent) {
		if onEvent == nil {
			return
		}
		ev.Depth, ev.URL, ev.ParentID = opts.Depth, target.String(), opts.ParentID
		if ev.Source == "" {
			ev.Source = target.Hostname()
		}
		onEvent(ev)
	}

	seen := time.Now().UTC()
	if opts.CachedDoc == nil {
		if existing, ok := loadExistingSourceByURL(ctx, pool, target.String()); ok {
			opts.CachedDoc = &existing
		}
	}

	var saved SourceDocument
	if opts.FollowLinksOnly {
		if opts.CachedDoc == nil || opts.CachedDoc.Outcome != SourceCandidates {
			return SourceDocument{}, fmt.Errorf("%w: check this page before following its links", deals.ErrInvalidInput)
		}
		saved = *opts.CachedDoc
	} else {
		runID, err := beginSourceCheck(ctx, pool, target, original, opts, seen)
		if err != nil {
			return SourceDocument{}, fmt.Errorf("begin source check: %w", err)
		}
		// Re-panics after recording, so callers still see the crash.
		defer func() {
			if r := recover(); r != nil {
				panicCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), opts.Limits.SaveTimeout)
				defer cancel()
				_ = markSourceInterrupted(panicCtx, pool, runID)
				panic(r)
			}
		}()
		slog.Info("source check started", "url", target.String(), "depth", opts.Depth)

		doc := checkPublicSource(ctx, publicSourceClient(opts.Limits.Fetch), target, gate, extractor, maxInputBytes, opts, emit)
		doc.FirstSeenAt, doc.LastCheckedAt = seen, time.Now().UTC()
		doc.OriginalURL = strings.TrimSpace(original)
		doc.ParentID, doc.Depth, doc.runRowID = opts.ParentID, opts.Depth, runID

		// Saving outlives the request so a finished check survives a closed page.
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), opts.Limits.SaveTimeout)
		defer cancel()
		failed := doc.Outcome == SourceFetchFailed || doc.Outcome == SourceExtractionFailed
		if failed && errors.Is(ctx.Err(), context.Canceled) {
			// The submitter went away. Cancellation says nothing about the source itself.
			slog.Warn("source check interrupted", "url", target.String(), "depth", opts.Depth)
			return SourceDocument{}, errors.Join(ctx.Err(), markSourceInterrupted(saveCtx, pool, runID))
		}
		if failed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			doc.LastError = fmt.Sprintf("timed out: exceeded the time budget (%s per child, %s per submission)", opts.Limits.ChildRunTimeout, opts.Limits.RunTimeout)
			for i := range doc.Issues {
				if doc.Issues[i].Level == IssueRun {
					doc.Issues[i].Detail = doc.LastError
				}
			}
		}
		saved, err = recordSourceCheck(saveCtx, pool, target.String(), doc)
		if err != nil {
			return SourceDocument{}, errors.Join(err, markSourceInterrupted(saveCtx, pool, runID))
		}
		slog.Info("source check finished", "url", target.String(), "depth", opts.Depth,
			"outcome", saved.Outcome, "elapsed_ms", time.Since(seen).Milliseconds(), "error", saved.LastError)
	}

	if saved.Outcome == SourceCandidates && opts.Depth == 0 {
		if stats, err := sourceLinkStats(ctx, pool, saved.Candidates); err == nil {
			saved.Links = &stats
		}
	}
	emit(StageEvent{Stage: StageDone, State: StageOK, Summary: string(saved.Outcome), Source: saved.Publisher, Document: &saved})

	// Bounded depth-1 recursion: follow the next Limits.ChildLinksPerRun links that have not been
	// checked yet, and await all child runs before returning.
	if opts.Depth >= maxRecursiveDepth || saved.Outcome != SourceCandidates || ctx.Err() != nil {
		return saved, nil
	}
	hops, err := nextSourceHops(ctx, pool, saved, opts.Limits.ChildLinksPerRun)
	if err != nil {
		slog.Error("select child links", "url", target.String(), "error", err)
		emit(StageEvent{Stage: StageLinks, State: StageFail, Summary: "could not select child links"})
		return saved, nil
	}
	if len(hops) == 0 {
		return saved, nil
	}
	var wg sync.WaitGroup
	for _, h := range hops {
		wg.Add(1)
		go func(h sourceHop) {
			defer wg.Done()
			childEvent := func(summary string) {
				if onEvent != nil {
					onEvent(StageEvent{Stage: StageError, State: StageFail, Summary: summary, Source: h.target.Hostname(),
						URL: h.target.String(), ParentID: saved.ID, Depth: opts.Depth + 1})
				}
			}
			// A panic in this goroutine would otherwise take down the whole server.
			defer func() {
				if r := recover(); r != nil {
					slog.Error("child source check panicked", "url", h.target.String(), "panic", r, "stack", string(debug.Stack()))
					childEvent("Child check crashed; see server log.")
				}
			}()
			childOpts := SourceOptions{FocusMerchant: h.merchant, Depth: opts.Depth + 1, ParentID: saved.ID, Limits: opts.Limits, Judge: opts.Judge, Gates: opts.Gates}
			if _, err := CheckPublicSourceStream(ctx, pool, h.target, h.target.String(), gate, extractor, maxInputBytes, childOpts, onEvent); err != nil {
				slog.Error("child source check failed", "url", h.target.String(), "parent", saved.CanonicalURL, "error", err)
				childEvent("Child check could not be saved.")
			}
		}(h)
	}
	wg.Wait()

	if ctx.Err() == nil {
		if stats, err := sourceLinkStats(ctx, pool, saved.Candidates); err == nil {
			saved.Links = &stats
			emit(StageEvent{Stage: StageLinks, State: StageOK, Summary: "links updated", Document: &saved})
		}
	}
	return saved, nil
}

func sourceAttr(node *html.Node, name string) string {
	for _, attr := range node.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return ""
}

func recordSourceCheck(ctx context.Context, pool *pgxpool.Pool, submitted string, doc SourceDocument) (SourceDocument, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return SourceDocument{}, err
	}
	defer tx.Rollback(ctx)
	// Serialize registry writes, not the outbound fetches, so URL aliases resolve consistently.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", sourceRegistryLock); err != nil {
		return SourceDocument{}, err
	}

	if doc.Issues == nil {
		doc.Issues = []SourceIssue{}
	}
	var knownURL, knownPublisher string
	knownErr := tx.QueryRow(ctx, `
		SELECT canonical_url, publisher FROM source_documents
		WHERE canonical_url = $1 OR $1 = ANY(submitted_urls)
		ORDER BY last_checked_at DESC, canonical_url
		LIMIT 1`, submitted).Scan(&knownURL, &knownPublisher)
	if knownErr != nil && !errors.Is(knownErr, pgx.ErrNoRows) {
		return SourceDocument{}, knownErr
	}
	if doc.Outcome == SourceFetchFailed && knownErr == nil {
		doc.CanonicalURL, doc.Publisher = knownURL, knownPublisher
	} else if knownErr == nil && knownURL == submitted && doc.CanonicalURL != submitted {
		// A lead recorded before a redirect could be resolved keeps its ID when first promoted.
		if _, err := tx.Exec(ctx, `
			UPDATE source_documents SET canonical_url = $2
			WHERE canonical_url = $1 AND outcome = ANY($3::text[]) AND last_extracted_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM source_documents WHERE canonical_url = $2)`, submitted, doc.CanonicalURL,
			[]string{string(SourcePending), string(SourceFetchFailed)}); err != nil {
			return SourceDocument{}, err
		}
	}

	extracted := doc.Outcome == SourceCandidates || doc.Outcome == SourceNoCandidates
	if extracted {
		doc.LastExtractedAt = &doc.LastCheckedAt
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO source_documents
			(canonical_url, original_url, submitted_urls, publisher, first_seen_at, last_checked_at,
			 last_extracted_at, publisher_modified_at, extraction_method,
			 gate_provider, gate_confidence, gate_kind, content_hash, cleaned_text, last_error, outcome, candidates,
			 parent_id, depth, focus_merchant, run_state, issues, blocks, human_override)
		VALUES ($1,$2,ARRAY[$3::text],$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,
		        (SELECT id FROM source_documents WHERE id::text = $18),$19,$20,$21,$22::jsonb,COALESCE($23::jsonb,'[]'::jsonb),$24::jsonb)
		ON CONFLICT (canonical_url) DO UPDATE SET
			submitted_urls = CASE WHEN $3 = ANY(source_documents.submitted_urls)
			                 THEN source_documents.submitted_urls
			                 ELSE array_append(source_documents.submitted_urls,$3) END,
			original_url = CASE WHEN EXCLUDED.first_seen_at < source_documents.first_seen_at THEN EXCLUDED.original_url ELSE source_documents.original_url END,
			first_seen_at = LEAST(EXCLUDED.first_seen_at,source_documents.first_seen_at),
			publisher = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.publisher ELSE source_documents.publisher END,
			last_checked_at = GREATEST(EXCLUDED.last_checked_at,source_documents.last_checked_at),
			last_extracted_at = GREATEST(EXCLUDED.last_extracted_at,source_documents.last_extracted_at),
			publisher_modified_at = COALESCE(EXCLUDED.publisher_modified_at,source_documents.publisher_modified_at),
			extraction_method = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.extraction_method ELSE source_documents.extraction_method END,
			gate_provider = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.gate_provider ELSE source_documents.gate_provider END,
			gate_confidence = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.gate_confidence ELSE source_documents.gate_confidence END,
			human_override = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.human_override ELSE source_documents.human_override END,
			gate_kind = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.gate_kind ELSE source_documents.gate_kind END,
			content_hash = CASE WHEN EXCLUDED.content_hash <> '' AND EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.content_hash ELSE source_documents.content_hash END,
			cleaned_text = CASE WHEN EXCLUDED.cleaned_text <> '' AND EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.cleaned_text ELSE source_documents.cleaned_text END,
			last_error = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.last_error ELSE source_documents.last_error END,
			outcome = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.outcome ELSE source_documents.outcome END,
			candidates = CASE WHEN EXCLUDED.last_extracted_at IS NOT NULL AND
			 (source_documents.last_extracted_at IS NULL OR EXCLUDED.last_extracted_at >= source_documents.last_extracted_at) THEN EXCLUDED.candidates ELSE source_documents.candidates END,
			blocks = CASE WHEN EXCLUDED.last_extracted_at IS NOT NULL AND
			 (source_documents.last_extracted_at IS NULL OR EXCLUDED.last_extracted_at >= source_documents.last_extracted_at) THEN EXCLUDED.blocks ELSE source_documents.blocks END,
			run_state = EXCLUDED.run_state,
			issues = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.issues ELSE source_documents.issues END,
			run_started_at = NULL,
			parent_id = COALESCE(source_documents.parent_id, EXCLUDED.parent_id),
			depth = LEAST(source_documents.depth, EXCLUDED.depth),
			focus_merchant = CASE WHEN EXCLUDED.last_extracted_at IS NOT NULL THEN EXCLUDED.focus_merchant ELSE source_documents.focus_merchant END
		RETURNING id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		          last_extracted_at, publisher_modified_at, extraction_method,
		          gate_provider, gate_confidence, gate_kind, content_hash,
		          length(cleaned_text), left(cleaned_text, 1000), last_error, outcome, candidates,
		          COALESCE(parent_id::text, ''), depth, focus_merchant, run_state, issues`,
		doc.CanonicalURL, doc.OriginalURL, submitted, doc.Publisher, doc.FirstSeenAt, doc.LastCheckedAt,
		doc.LastExtractedAt, doc.PublisherModifiedAt, doc.Method,
		string(doc.GateProvider), doc.GateConfidence, doc.GateKind, doc.ContentHash, doc.CleanedText,
		doc.LastError, doc.Outcome, doc.Candidates, doc.ParentID, doc.Depth, doc.FocusMerchant,
		RunIdle, doc.Issues, doc.Blocks, doc.Override,
	).Scan(&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher, &doc.FirstSeenAt,
		&doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt, &doc.Method,
		&doc.GateProvider, &doc.GateConfidence, &doc.GateKind, &doc.ContentHash,
		&doc.ContentBytes, &doc.TextPreview, &doc.LastError, &doc.Outcome, &doc.Candidates,
		&doc.ParentID, &doc.Depth, &doc.FocusMerchant, &doc.RunState, &doc.Issues)
	if err != nil {
		return SourceDocument{}, fmt.Errorf("save source check: %w", err)
	}
	doc.NormalizePrompt = normalizeInstructions(doc.FocusMerchant)
	// A redirect can land on a different document than the row that tracked this run.
	if doc.runRowID != "" && doc.runRowID != doc.ID {
		if _, err := tx.Exec(ctx, `DELETE FROM source_documents WHERE id = $1::uuid AND outcome = $2`, doc.runRowID, SourcePending); err != nil {
			return SourceDocument{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE source_documents SET run_state = $2, run_started_at = NULL WHERE id = $1::uuid`, doc.runRowID, RunIdle); err != nil {
			return SourceDocument{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return SourceDocument{}, err
	}
	return doc, nil
}

// ListSourceDocuments returns the most recent top-level pages plus all of their child pages.
func ListSourceDocuments(ctx context.Context, pool *pgxpool.Pool, recent int) ([]SourceDocument, error) {
	rows, err := pool.Query(ctx, `
		WITH top AS (
			SELECT id FROM source_documents WHERE depth = 0 OR parent_id IS NULL
			ORDER BY last_checked_at DESC, id LIMIT $1
		)
		SELECT id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		       last_extracted_at, publisher_modified_at, extraction_method,
		       gate_provider, gate_confidence, gate_kind, content_hash,
		       length(cleaned_text), left(cleaned_text, 1000), last_error, outcome, candidates,
		       run_state, run_started_at, COALESCE(parent_id::text, ''), depth, focus_merchant, issues, blocks, human_override
		FROM source_documents
		WHERE id IN (SELECT id FROM top) OR parent_id IN (SELECT id FROM top)
		ORDER BY last_checked_at DESC, id`, recent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	docs := make([]SourceDocument, 0)
	for rows.Next() {
		var doc SourceDocument
		if err := rows.Scan(&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher,
			&doc.FirstSeenAt, &doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt,
			&doc.Method, &doc.GateProvider, &doc.GateConfidence, &doc.GateKind,
			&doc.ContentHash, &doc.ContentBytes, &doc.TextPreview,
			&doc.LastError, &doc.Outcome, &doc.Candidates,
			&doc.RunState, &doc.RunStartedAt, &doc.ParentID, &doc.Depth, &doc.FocusMerchant, &doc.Issues, &doc.Blocks, &doc.Override); err != nil {
			return nil, err
		}
		doc.NormalizePrompt = normalizeInstructions(doc.FocusMerchant)
		docs = append(docs, doc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range docs {
		if docs[i].Outcome == SourceCandidates && docs[i].Depth == 0 {
			stats, err := sourceLinkStats(ctx, pool, docs[i].Candidates)
			if err != nil {
				return nil, err
			}
			docs[i].Links = &stats
		}
	}
	return docs, nil
}

func loadExistingSourceByURL(ctx context.Context, pool *pgxpool.Pool, canonicalURL string) (SourceDocument, bool) {
	if pool == nil || strings.TrimSpace(canonicalURL) == "" {
		return SourceDocument{}, false
	}
	var doc SourceDocument
	err := pool.QueryRow(ctx, `
		SELECT id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		       last_extracted_at, publisher_modified_at, extraction_method,
		       gate_provider, gate_confidence, gate_kind, content_hash,
		       length(cleaned_text), left(cleaned_text, 1000), last_error, outcome, candidates,
		       run_state, COALESCE(parent_id::text, ''), depth, focus_merchant, issues, human_override, blocks
		FROM source_documents
		WHERE canonical_url = $1`, canonicalURL,
	).Scan(
		&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher,
		&doc.FirstSeenAt, &doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt,
		&doc.Method, &doc.GateProvider, &doc.GateConfidence, &doc.GateKind,
		&doc.ContentHash, &doc.ContentBytes, &doc.TextPreview, &doc.LastError, &doc.Outcome, &doc.Candidates,
		&doc.RunState, &doc.ParentID, &doc.Depth, &doc.FocusMerchant, &doc.Issues, &doc.Override, &doc.Blocks,
	)
	if err != nil {
		return SourceDocument{}, false
	}
	doc.NormalizePrompt = normalizeInstructions(doc.FocusMerchant)
	return doc, true
}

var yearPattern = regexp.MustCompile(`\b(20[1-3][0-9])\b`)

// detectDocumentYear infers the year a source article covers using the precedence:
// 1. URL path (e.g. /2021-veterans-day-freebies-discounts/)
// 2. HTML <title> or <h1> text
// 3. Publisher modified timestamp metadata
func detectDocumentYear(rawURL string, root *html.Node, modTime *time.Time) int {
	if parsed, err := url.Parse(rawURL); err == nil {
		if m := yearPattern.FindStringSubmatch(parsed.Path); len(m) == 2 {
			if y, err := strconv.Atoi(m[1]); err == nil && y >= 2015 && y <= 2035 {
				return y
			}
		}
	}
	if root != nil {
		var headingYear int
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if headingYear != 0 {
				return
			}
			if n.Type == html.ElementNode && (n.Data == "title" || n.Data == "h1") {
				if m := yearPattern.FindStringSubmatch(visibleNodeText(n)); len(m) == 2 {
					if y, err := strconv.Atoi(m[1]); err == nil && y >= 2015 && y <= 2035 {
						headingYear = y
						return
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(root)
		if headingYear != 0 {
			return headingYear
		}
	}
	if modTime != nil && modTime.Year() >= 2015 && modTime.Year() <= 2035 {
		return modTime.Year()
	}
	return 0
}
