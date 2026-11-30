package ingest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mjsigg/raft-takehome/backend/ai"
)

// judgeMargin is how much page text on each side of the evidence Jev sees.
const judgeMargin = 800

// judgeOffers sends doubtful offers to review. It never deletes one, and an offer that could not
// be judged does not pass.
func judgeOffers(ctx context.Context, candidates []SourceCandidate, pageText string, opts SourceOptions) []SourceIssue {
	if opts.Judge == nil {
		return nil
	}
	found := make([]*SourceIssue, len(candidates))
	slots := make(chan struct{}, opts.Limits.ChunkConcurrency)
	var wg sync.WaitGroup
	for i := range candidates {
		if candidates[i].State == CandidateError {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			c := &candidates[i]
			review := func(code IssueCode, detail string) {
				c.State, c.Error, c.MissingFields, c.Overridable = CandidateError, detail, nil, true
				found[i] = &SourceIssue{Level: IssueOffer, Stage: StageNormalize, Code: code, Merchant: c.Listing.ObservedMerchant, Detail: detail}
			}
			defer func() {
				if r := recover(); r != nil {
					review(IssueOfferNotJudged, fmt.Sprintf("judging crashed: %v", r))
				}
			}()

			verdict, err := opts.Judge.JudgeOffer(ctx, ai.OfferClaim{Merchant: c.Listing.ObservedMerchant, Offer: c.Listing.OfferSummary,
				Quote: c.Evidence.Excerpt, PageText: judgeContext(pageText, c.Evidence.Excerpt)})
			if err != nil {
				review(IssueOfferNotJudged, "could not be judged: "+err.Error())
				return
			}
			c.Judgment = &verdict
			if problem := verdict.Review(opts.Gates); problem != "" {
				review(IssueOfferDoubted, fmt.Sprintf("Jev doubts this offer: %s (merchant %.2f, Veterans Day offer %.2f, supported %.2f)",
					problem, verdict.RightMerchant, verdict.VeteransOffer, verdict.Supported))
				return
			}
			if verdict.Supported < opts.Gates.SupportWarn {
				c.Warning = fmt.Sprintf("Check the offer against its excerpt: Jev is unsure the excerpt states all of it (%.2f)", verdict.Supported)
				found[i] = &SourceIssue{Level: IssueField, Stage: StageNormalize, Code: IssueOfferWeakSupport, Merchant: c.Listing.ObservedMerchant,
					Field: "offer_summary", Detail: c.Warning}
			}
		}(i)
	}
	wg.Wait()
	var issues []SourceIssue
	for _, issue := range found {
		if issue != nil {
			issues = append(issues, *issue)
		}
	}
	return issues
}

// judgeContext returns the page around the longest part of the evidence, or the evidence itself.
func judgeContext(page, excerpt string) string {
	longest := ""
	for _, part := range strings.Split(excerpt, "\n") {
		if len(part) > len(longest) {
			longest = part
		}
	}
	at := strings.Index(page, longest)
	if longest == "" || at < 0 {
		return excerpt
	}
	runes := []rune(page)
	start := utf8.RuneCountInString(page[:at])
	end := start + utf8.RuneCountInString(longest)
	return string(runes[max(0, start-judgeMargin):min(len(runes), end+judgeMargin)])
}
