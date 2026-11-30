package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"golang.org/x/net/html"
)

const (
	textPreviewBytes     = 1000
	defaultMaxInputBytes = 96 << 10 // used only when no limit is configured

	gateHumanOverride ai.Provider = "human_override"
	methodClaude                  = "claude"
)

// stageStop ends a check early: the outcome to record and how the stage is reported.
// Stages return it instead of touching the document, so only checkPublicSource does.
type stageStop struct {
	outcome SourceOutcome
	state   StageState
	summary string
	err     error
}

// checkPublicSource runs the automated stages in order and records each result on the document.
// Human promotion (CompareAndPromote) happens later, in promote.go.
func checkPublicSource(ctx context.Context, client *http.Client, target *url.URL, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int, opts SourceOptions, onEvent func(StageEvent)) SourceDocument {
	doc := SourceDocument{
		CanonicalURL: target.String(), Publisher: target.Hostname(),
		Outcome: SourcePending, Candidates: make([]SourceCandidate, 0),
		RunState: RunIdle, FocusMerchant: strings.TrimSpace(opts.FocusMerchant),
		NormalizePrompt: normalizeInstructions(opts.FocusMerchant),
	}
	report := stageReporter{target: target, depth: opts.Depth, onEvent: onEvent, doc: &doc}

	// 1. VerifyURL
	report.begin(StageVerifyURL, "fetching "+target.Hostname())
	page, stop := fetchPage(ctx, client, target, opts.Limits.Fetch.MaxPageBytes)
	if page.url != nil {
		doc.CanonicalURL, doc.Publisher = page.url.String(), page.url.Hostname()
	}
	if stop != nil {
		return report.stop(StageVerifyURL, *stop, nil)
	}
	report.end(StageVerifyURL, StageOK, "200 OK · "+doc.Publisher, nil)

	// 2. Extract
	report.begin(StageExtract, "parsing HTML → cleaned_text")
	text, stop := extractText(ctx, client, page, maxInputBytes, opts.Limits.Fetch.MaxCaptionBytes)
	if text.canonicalURL != "" {
		doc.CanonicalURL, doc.PublisherModifiedAt = text.canonicalURL, text.modifiedAt
	}
	if stop != nil {
		return report.stop(StageExtract, *stop, nil)
	}
	doc.ContentHash, doc.CleanedText = text.hash, text.cleaned
	size := fmt.Sprintf("%.1f KB · %s", float64(len(text.cleaned))/1024.0, text.hash[:8])

	// An unchanged page reuses its last result instead of paying for Jev and Claude again.
	if cached := reusableResult(doc, opts); cached != nil {
		doc.GateProvider, doc.GateConfidence, doc.GateKind = cached.GateProvider, cached.GateConfidence, cached.GateKind
		doc.Method, doc.Outcome, doc.Candidates = cached.Method, cached.Outcome, cached.Candidates
		doc.FocusMerchant = cached.FocusMerchant
		doc.NormalizePrompt = normalizeInstructions(cached.FocusMerchant)
		report.end(StageExtract, StageOK, size+" (cached)", nil)
		report.end(StageVerifyContent, StageOK, "cached · unchanged", nil)
		report.end(StageNormalize, StageOK, fmt.Sprintf("cached · %d candidate(s)", len(doc.Candidates)), nil)
		return doc
	}
	report.end(StageExtract, StageOK, size, nil)

	// 3. VerifyContent
	if opts.BypassGate {
		confidence := 1.0
		doc.GateProvider, doc.GateConfidence, doc.GateKind = gateHumanOverride, &confidence, "override"
		report.end(StageVerifyContent, StageOK, "human override · gate bypassed", nil)
	} else if gate != nil {
		report.begin(StageVerifyContent, "running System 1 intent gate")
		verdict, stop := checkRelevance(ctx, gate, doc.CanonicalURL, text.cleaned)
		if verdict != nil {
			doc.GateProvider, doc.GateConfidence, doc.GateKind = verdict.Provider, &verdict.Confidence, verdict.Kind
		}
		if stop != nil {
			return report.stop(StageVerifyContent, *stop, nil)
		}
		report.end(StageVerifyContent, StageOK, gateSummary(*verdict), nil)
	}

	// 4. Normalize
	if extractor == nil {
		return report.stop(StageNormalize, stageStop{outcome: SourceUnavailable, state: StageWarn, summary: "Claude key unset"}, nil)
	}
	report.begin(StageNormalize, "Claude normalizing offers")
	doc.Method = methodClaude
	found, stop := normalizeOffers(ctx, extractor, text, doc, opts)
	if stop != nil {
		return report.stop(StageNormalize, *stop, found.warnings)
	}
	doc.Candidates, doc.Outcome = found.candidates, found.outcome
	report.end(StageNormalize, found.state, found.summary, found.warnings)
	return doc
}

// fetchPage returns the HTML page. The page URL is set whenever a response was accepted, even
// if its content type is unsupported.
func fetchPage(ctx context.Context, client *http.Client, target *url.URL, maxBytes int64) (publicSourcePage, *stageStop) {
	page, err := fetchPublicSource(ctx, client, target, maxBytes)
	if err != nil {
		return publicSourcePage{}, &stageStop{outcome: SourceFetchFailed, state: StageFail, summary: "fetch failed", err: err}
	}
	if !page.html {
		return page, &stageStop{outcome: SourceUnsupported, state: StageWarn, summary: "unsupported content type",
			err: fmt.Errorf("response content-type is not HTML")}
	}
	return page, nil
}

// sourceText is everything later stages need from a page, with no HTML left to walk.
type sourceText struct {
	canonicalURL string
	modifiedAt   *time.Time
	year         int // the year the page covers, or 0 when unknown
	cleaned      string
	hash         string
	sections     []PageSection
	anchors      []pageAnchor
}

// extractText returns the metadata it found even when the text itself is unusable.
func extractText(ctx context.Context, client *http.Client, page publicSourcePage, maxInputBytes int, maxCaptionBytes int64) (sourceText, *stageStop) {
	article, err := html.Parse(strings.NewReader(string(page.body)))
	if err != nil {
		return sourceText{}, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "HTML parse error", err: err}
	}
	out := sourceText{canonicalURL: page.url.String()}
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
						out.modifiedAt = &modified
					}
				}
			case "link":
				if sourceAttr(node, "rel") == "canonical" {
					if canonical, err := ParsePublicSourceURL(sourceAttr(node, "href")); err == nil &&
						canonical.Host == page.url.Host &&
						strings.TrimRight(canonical.EscapedPath(), "/") == strings.TrimRight(page.url.EscapedPath(), "/") {
						out.canonicalURL = canonical.String()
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

	out.cleaned = visibleNodeText(main)
	if isYouTubeURL(page.url) {
		if transcript, ok := extractYouTubeText(ctx, client, string(page.body), maxCaptionBytes); ok {
			out.cleaned = transcript
		}
	} else {
		out.sections = extractPageSections(main)
	}
	if maxInputBytes <= 0 {
		maxInputBytes = defaultMaxInputBytes
	}
	if out.cleaned == "" || len(out.cleaned) > maxInputBytes {
		return out, &stageStop{outcome: SourceUnsupported, state: StageWarn,
			summary: fmt.Sprintf("empty or over %d-byte budget", maxInputBytes),
			err:     fmt.Errorf("page text is empty or over the %d-byte budget", maxInputBytes)}
	}
	sum := sha256.Sum256([]byte(out.cleaned))
	out.hash = hex.EncodeToString(sum[:])
	out.year = detectDocumentYear(out.canonicalURL, article, out.modifiedAt)
	out.anchors = extractPageAnchors(main, page.url)
	return out, nil
}

// reusableResult returns the last result when the page text is unchanged. A focused extraction
// only answers for its own merchant, and a human override always runs again.
func reusableResult(doc SourceDocument, opts SourceOptions) *SourceDocument {
	cached := opts.CachedDoc
	if opts.BypassGate || cached == nil || cached.ContentHash == "" || cached.ContentHash != doc.ContentHash {
		return nil
	}
	if cached.FocusMerchant != "" && cached.FocusMerchant != doc.FocusMerchant {
		return nil
	}
	switch cached.Outcome {
	case SourceCandidates, SourceIrrelevant, SourceNoCandidates:
		return cached
	}
	return nil
}

// checkRelevance returns the verdict whenever the gate answered, including when it blocks.
func checkRelevance(ctx context.Context, gate ai.SourceGate, pageURL, text string) (*ai.SourceGateResult, *stageStop) {
	verdict, err := gate.CheckSourceRelevance(ctx, pageURL, text)
	if err != nil {
		slog.Warn("source gate failed", "url", pageURL, "error", err)
		return nil, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "gate error", err: err}
	}
	if !verdict.Relevant {
		return &verdict, &stageStop{outcome: SourceIrrelevant, state: StageFail, summary: "blocked · " + gateSummary(verdict)}
	}
	return &verdict, nil
}

func gateSummary(v ai.SourceGateResult) string {
	return fmt.Sprintf("%s · %s · %.0f%%", v.Provider, v.Kind, v.Confidence*100)
}

type normalizedOffers struct {
	candidates []SourceCandidate
	warnings   []string
	outcome    SourceOutcome
	state      StageState
	summary    string
}

// normalizeOffers extracts grounded offers, then fills or flags their year from the page.
func normalizeOffers(ctx context.Context, extractor SourceExtractor, text sourceText, doc SourceDocument, opts SourceOptions) (normalizedOffers, *stageStop) {
	opts.Sections = text.sections
	candidates, warnings, err := extractSourceCandidates(ctx, extractor, text.cleaned, doc, opts, text.anchors)
	if err != nil {
		slog.Warn("source extraction failed", "url", doc.CanonicalURL, "error", err)
		return normalizedOffers{warnings: warnings}, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "extraction error", err: err}
	}
	if len(candidates) == 0 {
		return normalizedOffers{candidates: candidates, warnings: warnings, outcome: SourceNoCandidates, state: StageWarn, summary: "0 candidates"}, nil
	}

	currentYear := time.Now().UTC().Year()
	for i := range candidates {
		c := &candidates[i]
		if c.Listing.Year == nil && text.year > 0 {
			year := text.year
			c.Listing.Year = &year
			missing := c.MissingFields[:0]
			for _, f := range c.MissingFields {
				if f != "year" {
					missing = append(missing, f)
				}
			}
			c.MissingFields = missing
			if len(missing) == 0 && c.State == CandidateIncomplete {
				c.State = CandidateComplete
			}
		}
		if c.Listing.Year != nil && *c.Listing.Year < currentYear {
			c.MissingFields = append(c.MissingFields, fmt.Sprintf("stale_year_%d", *c.Listing.Year))
			if c.State == CandidateComplete {
				c.State = CandidateIncomplete
			}
		}
	}

	out := normalizedOffers{candidates: candidates, warnings: warnings, outcome: SourceCandidates, state: StageOK,
		summary: fmt.Sprintf("%d candidate(s)", len(candidates))}
	if text.year > 0 && text.year < currentYear {
		out.state = StageWarn
		out.summary = fmt.Sprintf("%d candidate(s) · stale %d source", len(candidates), text.year)
	} else if len(warnings) > 0 {
		out.summary = fmt.Sprintf("%d passed · %d skipped", len(candidates), len(warnings))
	}
	return out, nil
}

// stageReporter sends stage events with a snapshot of the document as it stands.
type stageReporter struct {
	target    *url.URL
	depth     int
	onEvent   func(StageEvent)
	doc       *SourceDocument
	startedAt time.Time // zero unless a stage is in progress
}

func (r *stageReporter) begin(stage Stage, summary string) {
	r.startedAt = time.Now()
	r.send(StageEvent{Stage: stage, State: StageRunning, Summary: summary})
}

func (r *stageReporter) end(stage Stage, state StageState, summary string, warnings []string) {
	ev := StageEvent{Stage: stage, State: state, Summary: summary, Warnings: warnings}
	if !r.startedAt.IsZero() {
		ev.ElapsedMs = time.Since(r.startedAt).Milliseconds()
		r.startedAt = time.Time{}
	}
	snap := *r.doc
	snap.ContentBytes = len(snap.CleanedText)
	snap.TextPreview = snap.CleanedText[:min(textPreviewBytes, len(snap.CleanedText))]
	ev.Document = &snap
	r.send(ev)
}

// stop records why the check ended early and returns the finished document.
func (r *stageReporter) stop(stage Stage, s stageStop, warnings []string) SourceDocument {
	r.doc.Outcome = s.outcome
	if s.err != nil {
		r.doc.LastError = s.err.Error()
	}
	r.end(stage, s.state, s.summary, warnings)
	return *r.doc
}

func (r *stageReporter) send(ev StageEvent) {
	if r.onEvent == nil {
		return
	}
	ev.Depth, ev.Source = r.depth, r.target.Hostname()
	r.onEvent(ev)
}
