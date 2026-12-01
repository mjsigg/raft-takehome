package ingest

// IssueLevel is how far a problem reaches. Each problem stops at its own level.
type IssueLevel string

const (
	IssueRun     IssueLevel = "run"     // the check failed
	IssueSection IssueLevel = "section" // part of the page was not read; the rest continues
	IssueOffer   IssueLevel = "offer"   // one offer needs human review
	IssueField   IssueLevel = "field"   // one unsupported value was removed; the offer survives
)

type IssueCode string

const (
	IssueFetchFailed      IssueCode = "fetch_failed"
	IssueUnsupported      IssueCode = "unsupported_content"
	IssueUnusableText     IssueCode = "unusable_text"
	IssueParseFailed      IssueCode = "parse_failed"
	IssueGateFailed       IssueCode = "gate_failed"
	IssueExtractionFailed IssueCode = "extraction_failed"
	IssueSectionFailed    IssueCode = "section_failed"
	IssueSectionsSkipped  IssueCode = "sections_skipped"
	IssuePageUnread       IssueCode = "page_unread"
	IssueOfferMalformed   IssueCode = "offer_malformed"
	IssueOfferUngrounded  IssueCode = "offer_ungrounded"
	IssueOfferDoubted     IssueCode = "offer_doubted"
	IssueOfferWeakSupport IssueCode = "offer_weak_support"
	IssueOfferNotJudged   IssueCode = "offer_not_judged"
	IssueFieldUnstated    IssueCode = "field_unstated"
	IssueStaleYear        IssueCode = "stale_year"
)

// SourceIssue is the single record of anything that went wrong during a check.
type SourceIssue struct {
	Level    IssueLevel `json:"level"`
	Stage    Stage      `json:"stage"`
	Code     IssueCode  `json:"code"`
	Merchant string     `json:"merchant,omitempty"`
	Field    string     `json:"field,omitempty"`
	Detail   string     `json:"detail"`
}

// partialExtraction reports whether some of the page was never read or judged, so the result must not be
// reused as if it were complete.
func partialExtraction(issues []SourceIssue) bool {
	for _, issue := range issues {
		if issue.Level == IssueSection || issue.Code == IssueOfferNotJudged {
			return true
		}
	}
	return false
}
