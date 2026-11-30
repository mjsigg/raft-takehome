package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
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
	Warnings  []string        `json:"warnings,omitempty"`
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
	ContentHash         string            `json:"content_hash,omitempty"`
	ContentBytes        int               `json:"content_bytes,omitempty"`
	TextPreview         string            `json:"text_preview,omitempty"`
	CleanedText         string            `json:"-"`
	LastError           string            `json:"last_error,omitempty"`
	Outcome             SourceOutcome     `json:"outcome"`
	Candidates          []SourceCandidate `json:"candidates"`
	RunState            RunState          `json:"run_state"`
	RunStartedAt        *time.Time        `json:"run_started_at,omitempty"`
	ParentID            string            `json:"parent_id,omitempty"`
	Depth               int               `json:"depth"`
	FocusMerchant       string            `json:"focus_merchant,omitempty"`
	// NormalizePrompt is the exact System 2 prompt for this document, including any merchant focus.
	NormalizePrompt string     `json:"normalize_prompt,omitempty"`
	Links           *LinkStats `json:"links,omitempty"`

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
	Fetch            FetchLimits
	Overpass         OverpassLimits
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
			childOpts := SourceOptions{FocusMerchant: h.merchant, Depth: opts.Depth + 1, ParentID: saved.ID, Limits: opts.Limits}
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

func checkPublicSource(ctx context.Context, client *http.Client, target *url.URL, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int, opts SourceOptions, onEvent func(StageEvent)) SourceDocument {
	doc := SourceDocument{
		CanonicalURL: target.String(), Publisher: target.Hostname(),
		Outcome: SourcePending, Candidates: make([]SourceCandidate, 0),
		RunState: RunIdle, FocusMerchant: strings.TrimSpace(opts.FocusMerchant),
		NormalizePrompt: normalizeInstructions(opts.FocusMerchant),
	}
	emit := func(ev StageEvent) {
		if onEvent != nil {
			ev.Depth = opts.Depth
			if ev.Source == "" {
				ev.Source = target.Hostname()
			}
			if ev.Document == nil && ev.State != StageRunning {
				snap := doc
				if len(snap.CleanedText) > 1000 {
					snap.TextPreview = snap.CleanedText[:1000]
				} else {
					snap.TextPreview = snap.CleanedText
				}
				snap.ContentBytes = len(snap.CleanedText)
				ev.Document = &snap
			}
			onEvent(ev)
		}
	}

	t0 := time.Now()
	emit(StageEvent{Stage: StageVerifyURL, State: StageRunning, Summary: "fetching " + target.Hostname()})
	page, err := fetchPublicSource(ctx, client, target, opts.Limits.Fetch.MaxPageBytes)
	if err != nil {
		doc.Outcome = SourceFetchFailed
		doc.LastError = err.Error()
		emit(StageEvent{Stage: StageVerifyURL, State: StageFail, Summary: "fetch failed", ElapsedMs: time.Since(t0).Milliseconds()})
		return doc
	}
	doc.CanonicalURL, doc.Publisher = page.url.String(), page.url.Hostname()
	if !page.html {
		doc.Outcome = SourceUnsupported
		doc.LastError = "response content-type is not HTML"
		emit(StageEvent{Stage: StageVerifyURL, State: StageWarn, Summary: "unsupported content type", ElapsedMs: time.Since(t0).Milliseconds()})
		return doc
	}
	emit(StageEvent{Stage: StageVerifyURL, State: StageOK, Summary: "200 OK · " + doc.Publisher, ElapsedMs: time.Since(t0).Milliseconds()})

	tExtract := time.Now()
	emit(StageEvent{Stage: StageExtract, State: StageRunning, Summary: "parsing HTML → cleaned_text"})
	article, err := html.Parse(strings.NewReader(string(page.body)))
	if err != nil {
		doc.Outcome = SourceExtractionFailed
		doc.LastError = err.Error()
		emit(StageEvent{Stage: StageExtract, State: StageFail, Summary: "HTML parse error", ElapsedMs: time.Since(tExtract).Milliseconds()})
		return doc
	}
	var main *html.Node
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode {
			switch node.Data {
			case "main":
				if main == nil {
					main = node
				}
			case "meta":
				if sourceAttr(node, "property") == "article:modified_time" {
					if modified, err := time.Parse(time.RFC3339, sourceAttr(node, "content")); err == nil {
						doc.PublisherModifiedAt = &modified
					}
				}
			case "link":
				if sourceAttr(node, "rel") == "canonical" {
					if canonical, err := ParsePublicSourceURL(sourceAttr(node, "href")); err == nil &&
						canonical.Host == page.url.Host &&
						strings.TrimRight(canonical.EscapedPath(), "/") == strings.TrimRight(page.url.EscapedPath(), "/") {
						doc.CanonicalURL = canonical.String()
					}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(article)
	if main == nil {
		main = article
	}
	text := visibleNodeText(main)
	if isYouTubeURL(page.url) {
		if ytText, ok := extractYouTubeText(ctx, client, string(page.body), opts.Limits.Fetch.MaxCaptionBytes); ok {
			text = ytText
			opts.Sections = nil
		}
	} else {
		opts.Sections = extractPageSections(main)
	}
	limit := maxInputBytes
	if limit <= 0 {
		limit = 96 << 10
	}
	if text == "" || len(text) > limit {
		doc.Outcome = SourceUnsupported
		doc.LastError = fmt.Sprintf("page text is empty or over the %d-byte budget", limit)
		emit(StageEvent{Stage: StageExtract, State: StageWarn, Summary: fmt.Sprintf("empty or over %d-byte budget", limit), ElapsedMs: time.Since(tExtract).Milliseconds()})
		return doc
	}
	sum := sha256.Sum256([]byte(text))
	doc.ContentHash = hex.EncodeToString(sum[:])
	doc.CleanedText = text

	// Short-circuit Jev + Claude when the fetched page's SHA-256 content_hash is unchanged
	// (unless the reviewer explicitly requested a human gate override).
	// A focused extraction only answers for its own merchant, so it is not reused for other requests.
	focusReusable := opts.CachedDoc != nil && (opts.CachedDoc.FocusMerchant == "" || opts.CachedDoc.FocusMerchant == doc.FocusMerchant)
	if !opts.BypassGate && focusReusable && opts.CachedDoc.ContentHash != "" && opts.CachedDoc.ContentHash == doc.ContentHash &&
		(opts.CachedDoc.Outcome == SourceCandidates || opts.CachedDoc.Outcome == SourceIrrelevant || opts.CachedDoc.Outcome == SourceNoCandidates) {
		doc.GateProvider = opts.CachedDoc.GateProvider
		doc.GateConfidence = opts.CachedDoc.GateConfidence
		doc.GateKind = opts.CachedDoc.GateKind
		doc.Method = opts.CachedDoc.Method
		doc.Outcome = opts.CachedDoc.Outcome
		doc.Candidates = opts.CachedDoc.Candidates
		doc.FocusMerchant = opts.CachedDoc.FocusMerchant
		doc.NormalizePrompt = normalizeInstructions(doc.FocusMerchant)
		emit(StageEvent{
			Stage:     StageExtract,
			State:     StageOK,
			Summary:   fmt.Sprintf("%.1f KB · %s (cached)", float64(len(text))/1024.0, doc.ContentHash[:8]),
			ElapsedMs: time.Since(tExtract).Milliseconds(),
		})
		emit(StageEvent{Stage: StageVerifyContent, State: StageOK, Summary: "cached · unchanged"})
		emit(StageEvent{Stage: StageNormalize, State: StageOK, Summary: fmt.Sprintf("cached · %d candidate(s)", len(doc.Candidates))})
		return doc
	}

	emit(StageEvent{
		Stage:     StageExtract,
		State:     StageOK,
		Summary:   fmt.Sprintf("%.1f KB · %s", float64(len(text))/1024.0, doc.ContentHash[:8]),
		ElapsedMs: time.Since(tExtract).Milliseconds(),
	})

	if opts.BypassGate {
		conf := 1.0
		doc.GateProvider = "human_override"
		doc.GateConfidence = &conf
		doc.GateKind = "override"
		emit(StageEvent{Stage: StageVerifyContent, State: StageOK, Summary: "human override · gate bypassed"})
	} else if gate != nil {
		tGate := time.Now()
		emit(StageEvent{Stage: StageVerifyContent, State: StageRunning, Summary: "running System 1 intent gate"})
		verdict, err := gate.CheckSourceRelevance(ctx, doc.CanonicalURL, text)
		if err != nil {
			slog.Warn("source gate failed", "publisher", doc.Publisher, "error", err)
			doc.Outcome = SourceExtractionFailed
			doc.LastError = err.Error()
			emit(StageEvent{Stage: StageVerifyContent, State: StageFail, Summary: "gate error", ElapsedMs: time.Since(tGate).Milliseconds()})
			return doc
		}
		conf := verdict.Confidence
		doc.GateProvider = verdict.Provider
		doc.GateConfidence = &conf
		doc.GateKind = verdict.Kind
		gateSummary := fmt.Sprintf("%s · %s · %.0f%%", verdict.Provider, verdict.Kind, verdict.Confidence*100)
		if !verdict.Relevant {
			doc.Outcome = SourceIrrelevant
			emit(StageEvent{Stage: StageVerifyContent, State: StageFail, Summary: "blocked · " + gateSummary, ElapsedMs: time.Since(tGate).Milliseconds()})
			return doc
		}
		emit(StageEvent{Stage: StageVerifyContent, State: StageOK, Summary: gateSummary, ElapsedMs: time.Since(tGate).Milliseconds()})
	}
	if extractor == nil {
		doc.Outcome = SourceUnavailable
		emit(StageEvent{Stage: StageNormalize, State: StageWarn, Summary: "Claude key unset"})
		return doc
	}
	var anchors []pageAnchor
	if opts.Depth == 0 {
		anchors = extractPageAnchors(main, page.url)
	}
	tNorm := time.Now()
	emit(StageEvent{Stage: StageNormalize, State: StageRunning, Summary: "Claude normalizing offers"})
	doc.Method = "claude"
	candidates, warnings, err := extractSourceCandidates(ctx, extractor, text, doc, opts, anchors)
	if err != nil {
		slog.Warn("source extraction failed", "publisher", doc.Publisher, "error", err)
		doc.Outcome = SourceExtractionFailed
		doc.LastError = err.Error()
		emit(StageEvent{Stage: StageNormalize, State: StageFail, Summary: "extraction error", Warnings: warnings, ElapsedMs: time.Since(tNorm).Milliseconds()})
		return doc
	}
	docYear := detectDocumentYear(doc.CanonicalURL, article, doc.PublisherModifiedAt)
	currentYear := time.Now().UTC().Year()
	for i := range candidates {
		if candidates[i].Listing.Year == nil && docYear > 0 {
			y := docYear
			candidates[i].Listing.Year = &y
			// Drop "year" from missing_fields now that document year filled it.
			filtered := candidates[i].MissingFields[:0]
			for _, f := range candidates[i].MissingFields {
				if f != "year" {
					filtered = append(filtered, f)
				}
			}
			candidates[i].MissingFields = filtered
			if len(filtered) == 0 && candidates[i].State == CandidateIncomplete {
				candidates[i].State = CandidateComplete
			}
		}
		if candidates[i].Listing.Year != nil && *candidates[i].Listing.Year < currentYear {
			staleTag := fmt.Sprintf("stale_year_%d", *candidates[i].Listing.Year)
			candidates[i].MissingFields = append(candidates[i].MissingFields, staleTag)
			if candidates[i].State == CandidateComplete {
				candidates[i].State = CandidateIncomplete
			}
		}
	}

	doc.Candidates, doc.Outcome = candidates, SourceNoCandidates
	if len(candidates) > 0 {
		doc.Outcome = SourceCandidates
		summary := fmt.Sprintf("%d candidate(s)", len(candidates))
		if docYear > 0 && docYear < currentYear {
			summary = fmt.Sprintf("%d candidate(s) · stale %d source", len(candidates), docYear)
		} else if len(warnings) > 0 {
			summary = fmt.Sprintf("%d passed · %d skipped", len(candidates), len(warnings))
		}
		normState := StageOK
		if docYear > 0 && docYear < currentYear {
			normState = StageWarn
		}
		emit(StageEvent{
			Stage:     StageNormalize,
			State:     normState,
			Summary:   summary,
			Warnings:  warnings,
			ElapsedMs: time.Since(tNorm).Milliseconds(),
		})
	} else {
		emit(StageEvent{Stage: StageNormalize, State: StageWarn, Summary: "0 candidates", Warnings: warnings, ElapsedMs: time.Since(tNorm).Milliseconds()})
	}
	return doc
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
			 parent_id, depth, focus_merchant, run_state)
		VALUES ($1,$2,ARRAY[$3::text],$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,
		        (SELECT id FROM source_documents WHERE id::text = $18),$19,$20,$21)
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
			gate_kind = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.gate_kind ELSE source_documents.gate_kind END,
			content_hash = CASE WHEN EXCLUDED.content_hash <> '' AND EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.content_hash ELSE source_documents.content_hash END,
			cleaned_text = CASE WHEN EXCLUDED.cleaned_text <> '' AND EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.cleaned_text ELSE source_documents.cleaned_text END,
			last_error = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.last_error ELSE source_documents.last_error END,
			outcome = CASE WHEN EXCLUDED.last_checked_at >= source_documents.last_checked_at THEN EXCLUDED.outcome ELSE source_documents.outcome END,
			candidates = CASE WHEN EXCLUDED.last_extracted_at IS NOT NULL AND
			 (source_documents.last_extracted_at IS NULL OR EXCLUDED.last_extracted_at >= source_documents.last_extracted_at) THEN EXCLUDED.candidates ELSE source_documents.candidates END,
			run_state = EXCLUDED.run_state,
			run_started_at = NULL,
			parent_id = COALESCE(source_documents.parent_id, EXCLUDED.parent_id),
			depth = LEAST(source_documents.depth, EXCLUDED.depth),
			focus_merchant = CASE WHEN EXCLUDED.last_extracted_at IS NOT NULL THEN EXCLUDED.focus_merchant ELSE source_documents.focus_merchant END
		RETURNING id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		          last_extracted_at, publisher_modified_at, extraction_method,
		          gate_provider, gate_confidence, gate_kind, content_hash,
		          length(cleaned_text), left(cleaned_text, 1000), last_error, outcome, candidates,
		          COALESCE(parent_id::text, ''), depth, focus_merchant, run_state`,
		doc.CanonicalURL, doc.OriginalURL, submitted, doc.Publisher, doc.FirstSeenAt, doc.LastCheckedAt,
		doc.LastExtractedAt, doc.PublisherModifiedAt, doc.Method,
		string(doc.GateProvider), doc.GateConfidence, doc.GateKind, doc.ContentHash, doc.CleanedText,
		doc.LastError, doc.Outcome, doc.Candidates, doc.ParentID, doc.Depth, doc.FocusMerchant,
		RunIdle,
	).Scan(&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher, &doc.FirstSeenAt,
		&doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt, &doc.Method,
		&doc.GateProvider, &doc.GateConfidence, &doc.GateKind, &doc.ContentHash,
		&doc.ContentBytes, &doc.TextPreview, &doc.LastError, &doc.Outcome, &doc.Candidates,
		&doc.ParentID, &doc.Depth, &doc.FocusMerchant, &doc.RunState)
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
		       run_state, run_started_at, COALESCE(parent_id::text, ''), depth, focus_merchant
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
			&doc.RunState, &doc.RunStartedAt, &doc.ParentID, &doc.Depth, &doc.FocusMerchant); err != nil {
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
		       run_state, COALESCE(parent_id::text, ''), depth, focus_merchant
		FROM source_documents
		WHERE canonical_url = $1`, canonicalURL,
	).Scan(
		&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher,
		&doc.FirstSeenAt, &doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt,
		&doc.Method, &doc.GateProvider, &doc.GateConfidence, &doc.GateKind,
		&doc.ContentHash, &doc.ContentBytes, &doc.TextPreview, &doc.LastError, &doc.Outcome, &doc.Candidates,
		&doc.RunState, &doc.ParentID, &doc.Depth, &doc.FocusMerchant,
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
