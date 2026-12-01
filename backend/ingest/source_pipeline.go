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
	code    IssueCode // set together with err
	err     error
}

// checkPublicSource runs the automated stages in order and records each result on the document.
// Human promotion (CompareAndPromote) happens later, in promote.go.
func checkPublicSource(ctx context.Context, client *http.Client, target *url.URL, gate ai.SourceGate, extractor SourceExtractor, maxInputBytes int, opts SourceOptions, onEvent func(StageEvent)) SourceDocument {
	doc := SourceDocument{
		CanonicalURL: target.String(), Publisher: target.Hostname(),
		Outcome: SourcePending, Candidates: make([]SourceCandidate, 0), Issues: make([]SourceIssue, 0),
		RunState: RunIdle, FocusMerchant: strings.TrimSpace(opts.FocusMerchant),
		NormalizePrompt: normalizeInstructions(opts.FocusMerchant),
	}
	report := stageReporter{target: target, depth: opts.Depth, onEvent: onEvent, doc: &doc}

	// 1. VerifyURL (X/Twitter URLs use our dedicated oEmbed / X API scraper)
	report.begin(StageVerifyURL, "fetching "+target.Hostname())
	var page publicSourcePage
	var stop *stageStop
	switch {
	case isXURL(target):
		page, stop = fetchXPage(ctx, client, target, opts)
	case target.Hostname() == "bsky.app":
		page, stop = fetchBlueskyPost(ctx, client, target)
	default:
		page, stop = fetchPage(ctx, client, target, opts.Limits.Fetch.MaxPageBytes)
	}
	if page.url != nil {
		doc.CanonicalURL, doc.Publisher = page.url.String(), page.url.Hostname()
	}
	if stop != nil {
		return report.stop(StageVerifyURL, *stop)
	}
	report.end(StageVerifyURL, StageOK, "200 OK · "+doc.Publisher)

	// 2. Extract
	report.begin(StageExtract, "parsing HTML → cleaned_text")
	text, stop := extractText(ctx, client, page, maxInputBytes, opts.Limits.Fetch.MaxCaptionBytes)
	if text.canonicalURL != "" {
		doc.CanonicalURL, doc.PublisherModifiedAt = text.canonicalURL, text.modifiedAt
	}
	if stop != nil {
		return report.stop(StageExtract, *stop)
	}
	doc.ContentHash, doc.CleanedText, doc.Blocks = text.hash, text.cleaned, text.blocks
	size := fmt.Sprintf("%.1f KB · %s", float64(len(text.cleaned))/1024.0, text.hash[:8])
	extractState := StageOK
	if len(text.issues) > 0 {
		extractState = StageWarn
		size += fmt.Sprintf(" · %d part(s) unread", len(text.issues))
	}

	// An unchanged page reuses its last result instead of paying for Jev and Claude again.
	// A partial read is never reused: an older saved result may not say what is missing.
	if cached := reusableResult(doc, opts); cached != nil && len(text.issues) == 0 {
		doc.GateProvider, doc.GateConfidence, doc.GateKind = cached.GateProvider, cached.GateConfidence, cached.GateKind
		doc.Method, doc.Outcome, doc.Candidates = cached.Method, cached.Outcome, cached.Candidates
		doc.Issues = append(doc.Issues, cached.Issues...)
		doc.FocusMerchant = cached.FocusMerchant
		doc.NormalizePrompt = normalizeInstructions(cached.FocusMerchant)
		report.end(StageExtract, StageOK, size+" (cached)")
		report.end(StageVerifyContent, StageOK, "cached · unchanged")
		report.end(StageNormalize, StageOK, fmt.Sprintf("cached · %d candidate(s)", len(doc.Candidates)))
		return doc
	}
	doc.Issues = append(doc.Issues, text.issues...)
	report.end(StageExtract, extractState, size)

	// 3. VerifyContent
	if opts.BypassGate {
		confidence := 1.0
		doc.GateProvider, doc.GateConfidence, doc.GateKind = gateHumanOverride, &confidence, "override"
		if o := opts.PageOverride; o != nil {
			record := *o
			if c := opts.CachedDoc; c != nil && c.Override != nil {
				record.Problem = c.Override.Problem // overridden again before a new page check
			} else if c != nil && c.GateKind != "" && c.GateConfidence != nil {
				record.Problem = fmt.Sprintf("page check said %s (%.2f)", c.GateKind, *c.GateConfidence)
			}
			doc.Override = &record
		}
		report.end(StageVerifyContent, StageOK, "human override · gate bypassed")
	} else if gate != nil {
		report.begin(StageVerifyContent, "running System 1 intent gate")
		verdict, stop := checkRelevance(ctx, gate, doc.CanonicalURL, text.cleaned)
		if verdict != nil {
			doc.GateProvider, doc.GateConfidence, doc.GateKind = verdict.Provider, &verdict.Confidence, verdict.Kind
		}
		if stop != nil {
			return report.stop(StageVerifyContent, *stop)
		}
		report.end(StageVerifyContent, StageOK, gateSummary(*verdict))
	}

	// 4. Normalize
	if extractor == nil {
		return report.stop(StageNormalize, stageStop{outcome: SourceUnavailable, state: StageWarn, summary: "Claude key unset"})
	}
	report.begin(StageNormalize, "Claude normalizing offers")
	doc.Method = methodClaude
	found, stop := normalizeOffers(ctx, extractor, text, doc, opts)
	doc.Issues = append(doc.Issues, found.issues...)
	if stop != nil {
		return report.stop(StageNormalize, *stop)
	}
	doc.Candidates, doc.Outcome = found.candidates, found.outcome
	report.end(StageNormalize, found.state, found.summary)
	return doc
}

// fetchPage returns the HTML page. The page URL is set whenever a response was accepted, even
// if its content type is unsupported.
func fetchPage(ctx context.Context, client *http.Client, target *url.URL, maxBytes int64) (publicSourcePage, *stageStop) {
	page, err := fetchPublicSource(ctx, client, target, maxBytes)
	if err != nil {
		return publicSourcePage{}, &stageStop{outcome: SourceFetchFailed, state: StageFail, summary: "fetch failed", code: IssueFetchFailed, err: err}
	}
	if !page.html && !page.pdf {
		return page, &stageStop{outcome: SourceUnsupported, state: StageWarn, summary: "unsupported content type",
			code: IssueUnsupported, err: fmt.Errorf("response content-type is not HTML")}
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
	blocks       []Block
	issues       []SourceIssue // parts of the source that were not read
}

// extractText returns the metadata it found even when the text itself is unusable.
func extractText(ctx context.Context, client *http.Client, page publicSourcePage, maxInputBytes int, maxCaptionBytes int64) (sourceText, *stageStop) {
	out := sourceText{canonicalURL: page.url.String()}
	var article *html.Node
	if page.pdf {
		cleaned, blocks, issues, err := extractPDFText(page.body)
		if err != nil {
			return sourceText{}, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "PDF parse error", code: IssueParseFailed, err: err}
		}
		out.cleaned, out.blocks, out.issues = cleaned, blocks, issues
	} else {
		var err error
		article, err = html.Parse(strings.NewReader(string(page.body)))
		if err != nil {
			return sourceText{}, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "HTML parse error", code: IssueParseFailed, err: err}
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

		out.cleaned, out.blocks = visibleNodeText(main), PageBlocks(main, page.url)
		if isYouTubeURL(page.url) {
			if transcript, ok := extractYouTubeText(ctx, client, string(page.body), maxCaptionBytes); ok {
				out.cleaned, out.blocks = transcript, textBlocks(transcript)
			}
		}
	}
	if maxInputBytes <= 0 {
		maxInputBytes = defaultMaxInputBytes
	}
	if out.cleaned == "" || len(out.cleaned) > maxInputBytes {
		return out, &stageStop{outcome: SourceUnsupported, state: StageWarn,
			summary: fmt.Sprintf("empty or over %d-byte budget", maxInputBytes),
			code:    IssueUnusableText,
			err:     fmt.Errorf("page text is empty or over the %d-byte budget", maxInputBytes)}
	}
	// Saved citations point at blocks, so a page is unchanged only if its blocks are.
	sum := sha256.New()
	for _, b := range out.blocks {
		fmt.Fprintf(sum, "%s %s\n", b.Kind, b.Text)
	}
	out.hash = hex.EncodeToString(sum.Sum(nil))
	out.year = detectDocumentYear(out.canonicalURL, article, out.modifiedAt)
	return out, nil
}

// reusableResult returns the last result when the page text is unchanged. A focused extraction
// only answers for its own merchant, a human override always runs again, and a result with
// unread sections or nothing usable is worth another try.
func reusableResult(doc SourceDocument, opts SourceOptions) *SourceDocument {
	cached := opts.CachedDoc
	if opts.BypassGate || cached == nil || cached.ContentHash == "" || cached.ContentHash != doc.ContentHash {
		return nil
	}
	// An override covers one run. The next run must face the page check again.
	if cached.GateProvider == gateHumanOverride {
		return nil
	}
	if cached.FocusMerchant != "" && cached.FocusMerchant != doc.FocusMerchant {
		return nil
	}
	if partialExtraction(cached.Issues) {
		return nil
	}
	switch cached.Outcome {
	case SourceIrrelevant, SourceNoCandidates:
		return cached
	case SourceCandidates:
		for _, c := range cached.Candidates {
			if c.State != CandidateError {
				return cached
			}
		}
	}
	return nil
}

// checkRelevance returns the verdict whenever the gate answered, including when it blocks.
func checkRelevance(ctx context.Context, gate ai.SourceGate, pageURL, text string) (*ai.SourceGateResult, *stageStop) {
	verdict, err := gate.CheckSourceRelevance(ctx, pageURL, text)
	if err != nil {
		slog.Warn("source gate failed", "url", pageURL, "error", err)
		return nil, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "gate error", code: IssueGateFailed, err: err}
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
	issues     []SourceIssue
	outcome    SourceOutcome
	state      StageState
	summary    string
}

// normalizeOffers extracts grounded offers, then fills or flags their year from the page.
func normalizeOffers(ctx context.Context, extractor SourceExtractor, text sourceText, doc SourceDocument, opts SourceOptions) (normalizedOffers, *stageStop) {
	candidates, issues, err := extractCitedCandidates(ctx, extractor, text.blocks, doc, opts)
	if err != nil {
		slog.Warn("source extraction failed", "url", doc.CanonicalURL, "error", err)
		return normalizedOffers{issues: issues}, &stageStop{outcome: SourceExtractionFailed, state: StageFail, summary: "extraction error", code: IssueExtractionFailed, err: err}
	}

	issues = append(issues, judgeOffers(ctx, candidates, text.cleaned, opts)...)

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
			issues = append(issues, SourceIssue{Level: IssueField, Stage: StageNormalize, Code: IssueStaleYear,
				Merchant: c.Listing.ObservedMerchant, Field: "year", Detail: fmt.Sprintf("offer is for %d", *c.Listing.Year)})
			if c.State == CandidateComplete {
				c.State = CandidateIncomplete
			}
		}
	}

	out := normalizedOffers{candidates: candidates, issues: issues, outcome: SourceCandidates, state: StageOK}
	rejected, sections, unreadable := 0, 0, 0
	for _, c := range candidates {
		if c.State == CandidateError {
			rejected++
		}
	}
	for _, issue := range issues {
		if issue.Level == IssueSection {
			sections++
		}
		if issue.Code == IssueOfferMalformed {
			unreadable++
		}
	}
	out.summary = fmt.Sprintf("%d passed", len(candidates)-rejected)
	if rejected > 0 {
		out.state = StageWarn
		out.summary += fmt.Sprintf(" · %d need review", rejected)
	}
	if unreadable > 0 {
		out.state = StageWarn
		out.summary += fmt.Sprintf(" · %d unreadable", unreadable)
	}
	if sections > 0 {
		out.state = StageWarn
		out.summary += fmt.Sprintf(" · %d section problem(s)", sections)
	}
	if text.year > 0 && text.year < currentYear {
		out.state = StageWarn
		out.summary += fmt.Sprintf(" · stale %d source", text.year)
	}
	if len(candidates) == 0 {
		out.outcome, out.state = SourceNoCandidates, StageWarn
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

func (r *stageReporter) end(stage Stage, state StageState, summary string) {
	ev := StageEvent{Stage: stage, State: state, Summary: summary}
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
func (r *stageReporter) stop(stage Stage, s stageStop) SourceDocument {
	r.doc.Outcome = s.outcome
	if s.err != nil {
		r.doc.LastError = s.err.Error()
		r.doc.Issues = append(r.doc.Issues, SourceIssue{Level: IssueRun, Stage: stage, Code: s.code, Detail: s.err.Error()})
	}
	r.end(stage, s.state, s.summary)
	return *r.doc
}

func (r *stageReporter) send(ev StageEvent) {
	if r.onEvent == nil {
		return
	}
	ev.Depth, ev.Source = r.depth, r.target.Hostname()
	r.onEvent(ev)
}
