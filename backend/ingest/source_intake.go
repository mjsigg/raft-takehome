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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/ai"
	"golang.org/x/net/html"
)

type SourceOutcome string

const (
	SourceFetchFailed      SourceOutcome = "fetch_failed"
	SourceUnsupported      SourceOutcome = "unsupported"
	SourceIrrelevant       SourceOutcome = "irrelevant"
	SourceUnavailable      SourceOutcome = "extraction_unavailable"
	SourceExtractionFailed SourceOutcome = "extraction_failed"
	SourceNoCandidates     SourceOutcome = "no_candidates"
	SourceCandidates       SourceOutcome = "candidates_produced"
)

// StageEvent reports live per-stage progress during CheckPublicSource.
type StageEvent struct {
	Stage     string          `json:"stage"`
	State     string          `json:"state"`
	Summary   string          `json:"summary"`
	Source    string          `json:"source,omitempty"`
	Depth     int             `json:"depth,omitempty"`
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
}

func CheckPublicSource(ctx context.Context, pool *pgxpool.Pool, target *url.URL, original string, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int) (SourceDocument, error) {
	return CheckPublicSourceStream(ctx, pool, target, original, gate, extractor, maxInputBytes, SourceOptions{}, nil)
}

const (
	maxRecursiveDepth = 1
	maxDetailHops     = 3
)

func CheckPublicSourceStream(ctx context.Context, pool *pgxpool.Pool, target *url.URL, original string, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int, opts SourceOptions, onEvent func(StageEvent)) (SourceDocument, error) {
	seen := time.Now().UTC()
	if opts.CachedDoc == nil && pool != nil {
		if existing, ok := loadExistingSourceByURL(ctx, pool, target.String()); ok {
			opts.CachedDoc = &existing
		}
	}
	doc := checkPublicSource(ctx, publicSourceClient(), target, gate, extractor, maxInputBytes, opts, onEvent)
	doc.FirstSeenAt, doc.LastCheckedAt = seen, time.Now().UTC()
	doc.OriginalURL = strings.TrimSpace(original)
	// Keep a completed check even if the submitter closes the page during the fetch.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	saved, err := recordSourceCheck(saveCtx, pool, target.String(), doc)
	if err != nil {
		return SourceDocument{}, err
	}
	if onEvent != nil {
		onEvent(StageEvent{Stage: "done", State: "ok", Summary: string(saved.Outcome), Source: saved.Publisher, Depth: opts.Depth, Document: &saved})
	}

	// Bounded depth-1 recursion: concurrently follow up to maxDetailHops unique anchor links
	// discovered on grounded candidates and await all child runs before returning.
	if opts.Depth < maxRecursiveDepth && saved.Outcome == SourceCandidates {
		type hop struct {
			target   *url.URL
			merchant string
		}
		var hops []hop
		seenURLs := map[string]bool{saved.CanonicalURL: true}
		for _, c := range saved.Candidates {
			if c.State == CandidateError || c.DetailURL == "" || seenURLs[c.DetailURL] {
				continue
			}
			parsed, parseErr := ParsePublicSourceURL(c.DetailURL)
			if parseErr != nil {
				continue
			}
			seenURLs[c.DetailURL] = true
			hops = append(hops, hop{target: parsed, merchant: c.Listing.ObservedMerchant})
			if len(hops) >= maxDetailHops {
				break
			}
		}
		if len(hops) > 0 {
			var wg sync.WaitGroup
			sem := make(chan struct{}, maxDetailHops)
			for _, h := range hops {
				wg.Add(1)
				go func(h hop) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					childOpts := SourceOptions{FocusMerchant: h.merchant, Depth: opts.Depth + 1}
					_, _ = CheckPublicSourceStream(ctx, pool, h.target, h.target.String(), gate, extractor, maxInputBytes, childOpts, onEvent)
				}(h)
			}
			wg.Wait()
		}
	}

	return saved, nil
}

func checkPublicSource(ctx context.Context, client *http.Client, target *url.URL, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int, opts SourceOptions, onEvent func(StageEvent)) SourceDocument {
	doc := SourceDocument{
		CanonicalURL: target.String(), Publisher: target.Hostname(),
		Outcome: SourceFetchFailed, Candidates: make([]SourceCandidate, 0),
	}
	emit := func(ev StageEvent) {
		if onEvent != nil {
			ev.Depth = opts.Depth
			if ev.Source == "" {
				ev.Source = target.Hostname()
			}
			if ev.Document == nil && ev.State != "running" {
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
	emit(StageEvent{Stage: "verify_url", State: "running", Summary: "fetching " + target.Hostname()})
	page, err := fetchPublicSource(ctx, client, target)
	if err != nil {
		doc.LastError = err.Error()
		emit(StageEvent{Stage: "verify_url", State: "fail", Summary: "fetch failed", ElapsedMs: time.Since(t0).Milliseconds()})
		return doc
	}
	doc.CanonicalURL, doc.Publisher = page.url.String(), page.url.Hostname()
	doc.Outcome = SourceUnsupported
	if !page.html {
		doc.LastError = "response content-type is not HTML"
		emit(StageEvent{Stage: "verify_url", State: "warn", Summary: "unsupported content type", ElapsedMs: time.Since(t0).Milliseconds()})
		return doc
	}
	emit(StageEvent{Stage: "verify_url", State: "ok", Summary: "200 OK · " + doc.Publisher, ElapsedMs: time.Since(t0).Milliseconds()})

	tExtract := time.Now()
	emit(StageEvent{Stage: "extract", State: "running", Summary: "parsing HTML → cleaned_text"})
	article, err := html.Parse(strings.NewReader(string(page.body)))
	if err != nil {
		doc.Outcome = SourceExtractionFailed
		doc.LastError = err.Error()
		emit(StageEvent{Stage: "extract", State: "fail", Summary: "HTML parse error", ElapsedMs: time.Since(tExtract).Milliseconds()})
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
		if ytText, ok := extractYouTubeText(ctx, client, string(page.body)); ok {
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
		emit(StageEvent{Stage: "extract", State: "warn", Summary: "empty or over 96 KB budget", ElapsedMs: time.Since(tExtract).Milliseconds()})
		return doc
	}
	sum := sha256.Sum256([]byte(text))
	doc.ContentHash = hex.EncodeToString(sum[:])
	doc.CleanedText = text

	// Short-circuit Jev + Claude when the fetched page's SHA-256 content_hash is unchanged
	// (unless the reviewer explicitly requested a human gate override).
	if !opts.BypassGate && opts.CachedDoc != nil && opts.CachedDoc.ContentHash != "" && opts.CachedDoc.ContentHash == doc.ContentHash &&
		(opts.CachedDoc.Outcome == SourceCandidates || opts.CachedDoc.Outcome == SourceIrrelevant || opts.CachedDoc.Outcome == SourceNoCandidates) {
		doc.GateProvider = opts.CachedDoc.GateProvider
		doc.GateConfidence = opts.CachedDoc.GateConfidence
		doc.GateKind = opts.CachedDoc.GateKind
		doc.Method = opts.CachedDoc.Method
		doc.Outcome = opts.CachedDoc.Outcome
		doc.Candidates = opts.CachedDoc.Candidates
		emit(StageEvent{
			Stage:     "extract",
			State:     "ok",
			Summary:   fmt.Sprintf("%.1f KB · %s (cached)", float64(len(text))/1024.0, doc.ContentHash[:8]),
			ElapsedMs: time.Since(tExtract).Milliseconds(),
		})
		emit(StageEvent{Stage: "verify_content", State: "ok", Summary: "cached · unchanged"})
		emit(StageEvent{Stage: "normalize", State: "ok", Summary: fmt.Sprintf("cached · %d candidate(s)", len(doc.Candidates))})
		return doc
	}

	emit(StageEvent{
		Stage:     "extract",
		State:     "ok",
		Summary:   fmt.Sprintf("%.1f KB · %s", float64(len(text))/1024.0, doc.ContentHash[:8]),
		ElapsedMs: time.Since(tExtract).Milliseconds(),
	})

	if opts.BypassGate {
		conf := 1.0
		doc.GateProvider = "human_override"
		doc.GateConfidence = &conf
		doc.GateKind = "override"
		emit(StageEvent{Stage: "verify_content", State: "ok", Summary: "human override · gate bypassed"})
	} else if gate != nil {
		tGate := time.Now()
		emit(StageEvent{Stage: "verify_content", State: "running", Summary: "running System 1 intent gate"})
		verdict, err := gate.CheckSourceRelevance(ctx, doc.CanonicalURL, text)
		if err != nil {
			slog.Warn("source gate failed", "publisher", doc.Publisher, "error", err)
			doc.Outcome = SourceExtractionFailed
			doc.LastError = err.Error()
			emit(StageEvent{Stage: "verify_content", State: "fail", Summary: "gate error", ElapsedMs: time.Since(tGate).Milliseconds()})
			return doc
		}
		conf := verdict.Confidence
		doc.GateProvider = verdict.Provider
		doc.GateConfidence = &conf
		doc.GateKind = verdict.Kind
		gateSummary := fmt.Sprintf("%s · %s · %.0f%%", verdict.Provider, verdict.Kind, verdict.Confidence*100)
		if !verdict.Relevant {
			doc.Outcome = SourceIrrelevant
			emit(StageEvent{Stage: "verify_content", State: "fail", Summary: "blocked · " + gateSummary, ElapsedMs: time.Since(tGate).Milliseconds()})
			return doc
		}
		emit(StageEvent{Stage: "verify_content", State: "ok", Summary: gateSummary, ElapsedMs: time.Since(tGate).Milliseconds()})
	}
	if extractor == nil {
		doc.Outcome = SourceUnavailable
		emit(StageEvent{Stage: "normalize", State: "warn", Summary: "Claude key unset"})
		return doc
	}
	var anchors []pageAnchor
	if opts.Depth == 0 {
		anchors = extractPageAnchors(main, page.url)
	}
	tNorm := time.Now()
	emit(StageEvent{Stage: "normalize", State: "running", Summary: "Claude normalizing offers"})
	doc.Method = "claude"
	candidates, warnings, err := extractSourceCandidates(ctx, extractor, text, doc, opts, anchors)
	if err != nil {
		slog.Warn("source extraction failed", "publisher", doc.Publisher, "error", err)
		doc.Outcome = SourceExtractionFailed
		doc.LastError = err.Error()
		emit(StageEvent{Stage: "normalize", State: "fail", Summary: "extraction error", Warnings: warnings, ElapsedMs: time.Since(tNorm).Milliseconds()})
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
		normState := "ok"
		if docYear > 0 && docYear < currentYear {
			normState = "warn"
		}
		emit(StageEvent{
			Stage:     "normalize",
			State:     normState,
			Summary:   summary,
			Warnings:  warnings,
			ElapsedMs: time.Since(tNorm).Milliseconds(),
		})
	} else {
		emit(StageEvent{Stage: "normalize", State: "warn", Summary: "0 candidates", Warnings: warnings, ElapsedMs: time.Since(tNorm).Milliseconds()})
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
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(271982405)"); err != nil {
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
			WHERE canonical_url = $1 AND outcome = 'fetch_failed' AND last_extracted_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM source_documents WHERE canonical_url = $2)`, submitted, doc.CanonicalURL); err != nil {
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
			 gate_provider, gate_confidence, gate_kind, content_hash, cleaned_text, last_error, outcome, candidates)
		VALUES ($1,$2,ARRAY[$3::text],$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb)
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
			 (source_documents.last_extracted_at IS NULL OR EXCLUDED.last_extracted_at >= source_documents.last_extracted_at) THEN EXCLUDED.candidates ELSE source_documents.candidates END
		RETURNING id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		          last_extracted_at, publisher_modified_at, extraction_method,
		          gate_provider, gate_confidence, gate_kind, content_hash,
		          length(cleaned_text), left(cleaned_text, 1000), last_error, outcome, candidates`,
		doc.CanonicalURL, doc.OriginalURL, submitted, doc.Publisher, doc.FirstSeenAt, doc.LastCheckedAt,
		doc.LastExtractedAt, doc.PublisherModifiedAt, doc.Method,
		string(doc.GateProvider), doc.GateConfidence, doc.GateKind, doc.ContentHash, doc.CleanedText,
		doc.LastError, doc.Outcome, doc.Candidates,
	).Scan(&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher, &doc.FirstSeenAt,
		&doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt, &doc.Method,
		&doc.GateProvider, &doc.GateConfidence, &doc.GateKind, &doc.ContentHash,
		&doc.ContentBytes, &doc.TextPreview, &doc.LastError, &doc.Outcome, &doc.Candidates)
	if err != nil {
		return SourceDocument{}, fmt.Errorf("save source check: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SourceDocument{}, err
	}
	return doc, nil
}

func ListSourceDocuments(ctx context.Context, pool *pgxpool.Pool) ([]SourceDocument, error) {
	rows, err := pool.Query(ctx, `
		SELECT id::text, canonical_url, original_url, publisher, first_seen_at, last_checked_at,
		       last_extracted_at, publisher_modified_at, extraction_method,
		       gate_provider, gate_confidence, gate_kind, content_hash,
		       length(cleaned_text), left(cleaned_text, 1000), last_error, outcome, candidates
		FROM source_documents ORDER BY last_checked_at DESC, id LIMIT 10`)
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
			&doc.LastError, &doc.Outcome, &doc.Candidates); err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, rows.Err()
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
		       last_error, outcome, candidates
		FROM source_documents
		WHERE canonical_url = $1`, canonicalURL,
	).Scan(
		&doc.ID, &doc.CanonicalURL, &doc.OriginalURL, &doc.Publisher,
		&doc.FirstSeenAt, &doc.LastCheckedAt, &doc.LastExtractedAt, &doc.PublisherModifiedAt,
		&doc.Method, &doc.GateProvider, &doc.GateConfidence, &doc.GateKind,
		&doc.ContentHash, &doc.LastError, &doc.Outcome, &doc.Candidates,
	)
	if err != nil {
		return SourceDocument{}, false
	}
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
