package deals

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInvalidTriage = errors.New("invalid triage decision")

type TriageAction string

const (
	TriageApprove      TriageAction = "approve"
	TriageFlagConflict TriageAction = "flag_conflict"
	TriageEdit         TriageAction = "edit"
	TriageReject       TriageAction = "reject"
)

type TriageDecision struct {
	ID            string       `json:"id,omitempty"`
	DealListingID string       `json:"deal_listing_id"`
	Action        TriageAction `json:"action"`
	OverrideGrade *Grade       `json:"override_grade,omitempty"`
	Note          string       `json:"note"`
	Reviewer      string       `json:"reviewer"`
	CreatedAt     time.Time    `json:"created_at,omitempty"`
}

type TriageInput struct {
	DealListingID string `json:"deal_listing_id"`
	Action        string `json:"action"`
	OverrideGrade string `json:"override_grade,omitempty"`
	Note          string `json:"note"`
	Reviewer      string `json:"reviewer"`
}

func ParseTriageInput(in TriageInput) (TriageDecision, error) {
	listingID := strings.TrimSpace(in.DealListingID)
	if listingID == "" {
		return TriageDecision{}, fmt.Errorf("%w: deal_listing_id is required", ErrInvalidTriage)
	}
	action := TriageAction(strings.TrimSpace(in.Action))
	switch action {
	case TriageApprove, TriageFlagConflict, TriageEdit, TriageReject:
	default:
		return TriageDecision{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidTriage, in.Action)
	}

	var overrideGrade *Grade
	if raw := strings.TrimSpace(in.OverrideGrade); raw != "" {
		g, err := ParseGrade(raw)
		if err != nil {
			return TriageDecision{}, fmt.Errorf("%w: %v", ErrInvalidTriage, err)
		}
		overrideGrade = &g
	}

	reviewer := strings.TrimSpace(in.Reviewer)
	if reviewer == "" {
		reviewer = "operator"
	}

	return TriageDecision{
		DealListingID: listingID,
		Action:        action,
		OverrideGrade: overrideGrade,
		Note:          strings.TrimSpace(in.Note),
		Reviewer:      reviewer,
	}, nil
}
