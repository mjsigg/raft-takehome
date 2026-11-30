package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
)

// ResolveInput names saved offers on one page. ContentHash is the page the reviewer was looking at.
type ResolveInput struct {
	SourceDocumentID string `json:"-"`
	ContentHash      string `json:"content_hash"`
	Candidates       []int  `json:"candidates"`
}

// ResolveEvent reports one offer, or the whole request when Index is -1.
type ResolveEvent struct {
	Index      int               `json:"index"`
	State      StageState        `json:"state"`
	Error      string            `json:"error,omitempty"`
	Resolution *ResolutionRecord `json:"resolution,omitempty"`
}

// ResolutionRecord is how a Resolution is saved and shown.
type ResolutionRecord struct {
	Verdict      string                 `json:"verdict"` // fixed | pages_disagree | not_an_offer | cannot_tell
	Assessment   string                 `json:"assessment,omitempty"`
	Reason       string                 `json:"reason,omitempty"`
	Listing      *ObservedListing       `json:"listing,omitempty"`
	Citations    *Citations             `json:"citations,omitempty"`
	Excerpt      string                 `json:"excerpt,omitempty"`
	Linked       *LinkedEvidence        `json:"linked,omitempty"`
	Changes      []SourcedChange        `json:"changes,omitempty"`
	Dropped      []ResolveField         `json:"dropped,omitempty"`
	StillDoubted string                 `json:"still_doubted,omitempty"`
	Warning      string                 `json:"warning,omitempty"`
	EditJudgment *ai.ResolutionJudgment `json:"edit_judgment,omitempty"`
	Conflicts    []Conflict             `json:"conflicts,omitempty"`
	At           time.Time              `json:"at"`
}

func resolutionRecord(r Resolution, at time.Time) ResolutionRecord {
	switch r := r.(type) {
	case FixedOffer:
		return ResolutionRecord{Verdict: "fixed", Assessment: r.Assessment, Listing: &r.Listing, Citations: &r.Citations, Excerpt: r.Excerpt, Linked: r.Linked,
			Changes: r.Changes, Dropped: r.Dropped, StillDoubted: r.StillDoubted, Warning: r.Warning, EditJudgment: r.EditJudgment, At: at}
	case PagesDisagree:
		return ResolutionRecord{Verdict: "pages_disagree", Assessment: r.Assessment, Conflicts: r.Conflicts, At: at}
	case NotAnOffer:
		return ResolutionRecord{Verdict: "not_an_offer", Reason: r.Reason, At: at}
	case CannotTell:
		return ResolutionRecord{Verdict: "cannot_tell", Reason: r.Missing, At: at}
	}
	panic(fmt.Sprintf("unknown resolution %T", r)) // Resolution is sealed
}

// ResolveRun is a started request. Only BeginResolve builds one.
type ResolveRun struct {
	doc     SourceDocument
	indexes []int
	opts    SourceOptions
}

// BeginResolve checks the request against the saved page and marks the page running, in one step,
// so two checks of a page never overlap.
func BeginResolve(ctx context.Context, pool *pgxpool.Pool, in ResolveInput, opts SourceOptions) (ResolveRun, error) {
	limit := opts.Limits.Resolve.MaxOffers
	if len(in.Candidates) == 0 || len(in.Candidates) > limit {
		return ResolveRun{}, fmt.Errorf("%w: choose 1 to %d offers, got %d", deals.ErrInvalidInput, limit, len(in.Candidates))
	}
	indexes := slices.Clone(in.Candidates)
	slices.Sort(indexes)
	if len(slices.Compact(slices.Clone(indexes))) != len(indexes) {
		return ResolveRun{}, fmt.Errorf("%w: an offer is listed twice", deals.ErrInvalidInput)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return ResolveRun{}, err
	}
	defer tx.Rollback(ctx)
	var doc SourceDocument
	err = tx.QueryRow(ctx, `
		SELECT id::text, canonical_url, publisher, gate_provider, gate_kind, content_hash, cleaned_text, candidates, blocks, run_state
		FROM source_documents WHERE id::text = $1 FOR UPDATE`, in.SourceDocumentID).Scan(
		&doc.ID, &doc.CanonicalURL, &doc.Publisher, &doc.GateProvider, &doc.GateKind, &doc.ContentHash, &doc.CleanedText, &doc.Candidates, &doc.Blocks, &doc.RunState)
	if errors.Is(err, pgx.ErrNoRows) {
		return ResolveRun{}, fmt.Errorf("%w: %s", ErrSourceNotFound, in.SourceDocumentID)
	}
	if err != nil {
		return ResolveRun{}, fmt.Errorf("ingest.BeginResolve: %w", err)
	}
	if doc.RunState == RunRunning {
		return ResolveRun{}, fmt.Errorf("%w: this page is being checked", deals.ErrInvalidInput)
	}
	if in.ContentHash == "" || doc.ContentHash != in.ContentHash {
		return ResolveRun{}, fmt.Errorf("%w: the page has changed since it was shown; reload it", deals.ErrInvalidInput)
	}
	for _, i := range indexes {
		if i < 0 || i >= len(doc.Candidates) {
			return ResolveRun{}, fmt.Errorf("%w: index %d", ErrCandidateNotFound, i)
		}
		c := doc.Candidates[i]
		if c.Override != nil || c.Error == "" && c.Warning == "" && len(c.MissingFields) == 0 {
			return ResolveRun{}, fmt.Errorf("%w: %q has nothing to resolve", deals.ErrInvalidInput, c.Listing.ObservedMerchant)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE source_documents SET run_state = $2, run_started_at = now() WHERE id = $1::uuid`, doc.ID, RunRunning); err != nil {
		return ResolveRun{}, err
	}
	return ResolveRun{doc: doc, indexes: indexes, opts: opts}, tx.Commit(ctx)
}

// Resolve looks at each offer on its own, reports each result as it arrives, and saves them all
// once. One offer's failure does not affect the others.
func (run ResolveRun) Resolve(ctx context.Context, pool *pgxpool.Pool, model SourceExtractor, onEvent func(ResolveEvent)) error {
	limits := run.opts.Limits
	// Results that arrived are saved even if the browser left.
	saveCtx := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(ctx, limits.RunTimeout)
	defer cancel()

	// 1. One call per offer
	client := publicSourceClient(limits.Fetch)
	found := make(map[int]ResolutionRecord)
	var mu sync.Mutex
	slots := make(chan struct{}, limits.Resolve.Concurrency)
	var wg sync.WaitGroup
	for _, i := range run.indexes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("resolving an offer crashed", "document", run.doc.ID, "index", i, "panic", r)
					onEvent(ResolveEvent{Index: i, State: StageFail, Error: "Resolving this offer crashed; see server log."})
				}
			}()
			onEvent(ResolveEvent{Index: i, State: StageRunning})
			result, err := resolveOffer(ctx, client, model, run.doc, run.doc.Candidates[i], run.opts)
			if err != nil {
				slog.Warn("offer not resolved", "document", run.doc.ID, "index", i, "error", err)
				onEvent(ResolveEvent{Index: i, State: StageFail, Error: err.Error()})
				return
			}
			record := resolutionRecord(result, time.Now().UTC())
			mu.Lock()
			found[i] = record
			mu.Unlock()
			onEvent(ResolveEvent{Index: i, State: StageOK, Resolution: &record})
		}(i)
	}
	wg.Wait()

	// 2. One save. Only the resolutions are written, and only onto offers that have not changed.
	saveCtx, cancelSave := context.WithTimeout(saveCtx, limits.SaveTimeout)
	defer cancelSave()
	if err := run.save(saveCtx, pool, found); err != nil {
		return errors.Join(err, markSourceInterrupted(saveCtx, pool, run.doc.ID))
	}
	return nil
}

func (run ResolveRun) save(ctx context.Context, pool *pgxpool.Pool, found map[int]ResolutionRecord) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var hash string
	var current []SourceCandidate
	if err := tx.QueryRow(ctx, `SELECT content_hash, candidates FROM source_documents WHERE id = $1::uuid FOR UPDATE`, run.doc.ID).Scan(&hash, &current); err != nil {
		return fmt.Errorf("ingest.ResolveRun.save: %w", err)
	}
	for i, record := range found {
		// A promotion, or another check, may have changed the offer meanwhile. That wins.
		if hash == run.doc.ContentHash && i < len(current) && reflect.DeepEqual(current[i], run.doc.Candidates[i]) {
			current[i].Resolution = &record
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE source_documents SET candidates = $2, run_state = $3, run_started_at = NULL WHERE id = $1::uuid`, run.doc.ID, current, RunIdle); err != nil {
		return fmt.Errorf("ingest.ResolveRun.save: %w", err)
	}
	return tx.Commit(ctx)
}

// AcceptResolveInput names one resolved offer on a page to apply onto the saved candidate.
type AcceptResolveInput struct {
	SourceDocumentID string `json:"-"`
	ContentHash      string `json:"content_hash"`
	CandidateIndex   int    `json:"candidate_index"`
}

// AcceptResolution applies a saved FixedOffer resolution onto its candidate. If Jev still doubts
// the fixed offer, it stays in CandidateError and still requires a human override reason at promotion.
func AcceptResolution(ctx context.Context, pool *pgxpool.Pool, in AcceptResolveInput) (SourceCandidate, error) {
	id := strings.TrimSpace(in.SourceDocumentID)
	if id == "" {
		return SourceCandidate{}, fmt.Errorf("%w: source_document_id is required", deals.ErrInvalidInput)
	}
	if in.CandidateIndex < 0 {
		return SourceCandidate{}, fmt.Errorf("%w: candidate_index must be >= 0", deals.ErrInvalidInput)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return SourceCandidate{}, err
	}
	defer tx.Rollback(ctx)

	var doc SourceDocument
	err = tx.QueryRow(ctx, `
		SELECT id::text, content_hash, candidates, blocks, run_state
		FROM source_documents WHERE id::text = $1 FOR UPDATE`, id).Scan(
		&doc.ID, &doc.ContentHash, &doc.Candidates, &doc.Blocks, &doc.RunState)
	if errors.Is(err, pgx.ErrNoRows) {
		return SourceCandidate{}, fmt.Errorf("%w: %s", ErrSourceNotFound, id)
	}
	if err != nil {
		return SourceCandidate{}, fmt.Errorf("ingest.AcceptResolution: %w", err)
	}
	if doc.RunState == RunRunning {
		return SourceCandidate{}, fmt.Errorf("%w: this page is being checked", deals.ErrInvalidInput)
	}
	if in.ContentHash == "" || doc.ContentHash != in.ContentHash {
		return SourceCandidate{}, fmt.Errorf("%w: the page has changed since it was shown; reload it", deals.ErrInvalidInput)
	}
	if in.CandidateIndex >= len(doc.Candidates) {
		return SourceCandidate{}, fmt.Errorf("%w: index %d", ErrCandidateNotFound, in.CandidateIndex)
	}

	c := doc.Candidates[in.CandidateIndex]
	res := c.Resolution
	if res == nil || res.Verdict != "fixed" || len(res.Changes) == 0 || res.Listing == nil || res.Citations == nil {
		return SourceCandidate{}, fmt.Errorf("%w: this offer has no accepted edits to apply", deals.ErrInvalidInput)
	}
	if text := citedText(*res.Citations, doc.Blocks); text == "" || text != res.Excerpt {
		return SourceCandidate{}, fmt.Errorf("%w: the resolution's citations no longer match the saved page", deals.ErrInvalidInput)
	}

	c.Listing.ObservedListing = *res.Listing
	c.Citations = res.Citations
	c.Evidence.Excerpt = res.Excerpt
	if res.Linked != nil {
		c.LinkedEvidence = res.Linked
	}
	c.Warning = res.Warning
	if res.StillDoubted != "" {
		c.State = CandidateError
		c.Error = res.StillDoubted
		c.MissingFields = nil
		c.Overridable = true
	} else {
		c.Error = ""
		c.State, c.MissingFields = computeCandidateState(c.Listing.ObservedListing)
		c.Overridable = false
	}
	c.Resolution = nil
	doc.Candidates[in.CandidateIndex] = c

	if _, err := tx.Exec(ctx, `UPDATE source_documents SET candidates = $2 WHERE id = $1::uuid`, doc.ID, doc.Candidates); err != nil {
		return SourceCandidate{}, fmt.Errorf("ingest.AcceptResolution save: %w", err)
	}
	return c, tx.Commit(ctx)
}
