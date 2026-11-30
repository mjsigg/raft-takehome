package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

const (
	DefaultJevTimeout        = 15 * time.Second
	DefaultJevMaxInputBytes  = 8192
	DefaultJevConfidenceGate = 0.50
	jevSystemOnePath         = "/systemone"
)

// JevConfig holds the parsed upstream metadata and budgets for JevClient.
type JevConfig struct {
	BaseURL          string
	APIKey           string
	Model            string
	Timeout          time.Duration
	MaxInputBytes    int
	MaxResponseBytes int64
	ConfidenceGate   float64
}

// JevClient calls TypeSafe's System One API (jev-latest) for calibrated System 1 judgments.
// Remote errors are returned explicitly — never silently swallowed.
type JevClient struct {
	baseURL          string
	apiKey           string
	model            string
	maxInputBytes    int
	maxResponseBytes int64
	confidenceGate   float64
	client           *http.Client
}

type jevQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type jevSystemOneRequest struct {
	Model     string                 `json:"model"`
	State     any                    `json:"state"`
	Questions map[string]jevQuestion `json:"questions"`
}

type jevAnswer struct {
	Type       string  `json:"type"`
	Noul       float64 `json:"noul"`
	Choice     string  `json:"choice"`
	Score      int     `json:"score"`
	Confidence float64 `json:"confidence"`
}

type jevSystemOneResponse struct {
	Model   string               `json:"model"`
	Answers map[string]jevAnswer `json:"answers"`
}

// NewJevClient parses and validates JevConfig into a configured JevClient.
func NewJevClient(cfg JevConfig) (*JevClient, error) {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	parsed, err := url.ParseRequestURI(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("ai.NewJevClient: base URL must be an absolute HTTP or HTTPS URL")
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("ai.NewJevClient: API key is required")
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("ai.NewJevClient: model is required")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultJevTimeout
	}
	maxInput := cfg.MaxInputBytes
	if maxInput <= 0 {
		maxInput = DefaultJevMaxInputBytes
	}
	maxResponse := cfg.MaxResponseBytes
	if maxResponse <= 0 {
		maxResponse = DefaultMaxResponseBytes
	}
	gate := cfg.ConfidenceGate
	if gate <= 0 || gate > 1 {
		gate = DefaultJevConfidenceGate
	}
	return &JevClient{
		baseURL:          strings.TrimRight(parsed.String(), "/"),
		apiKey:           apiKey,
		model:            model,
		maxInputBytes:    maxInput,
		maxResponseBytes: maxResponse,
		confidenceGate:   gate,
		client:           &http.Client{Timeout: timeout},
	}, nil
}

func (j *JevClient) Grade(ctx context.Context, snap GradeSnapshot) (Judgment, error) {
	decoded, err := j.sendSystemOne(ctx, "ai.JevClient.Grade", jevSystemOneRequest{
		Model: j.model,
		State: snap,
		Questions: map[string]jevQuestion{
			"reliability_grade": {
				Type:         "choice",
				Instructions: "Classify the business's Veterans Day offer reliability grade.",
				Criteria: map[string]string{
					string(deals.GradeConfirmed): "Verified active for the current year from an authoritative or approved source",
					string(deals.GradeLikely):    "Consistent participation across 3+ years",
					string(deals.GradePossible):  "Intermittent participation (1-2 years) or single mention",
					string(deals.GradeUnsure):    "Conflicting reports or unverified tip",
				},
			},
			"is_legitimate_offer": {
				Type:         "noul",
				Instructions: "Is this a legitimate Veterans Day offer?",
			},
			"corroboration_strength": {
				Type:         "score",
				Instructions: "How strong is the corroborating evidence?",
				Criteria:     []string{"none", "weak", "moderate", "strong", "authoritative"},
			},
		},
	})
	if err != nil {
		return Judgment{}, err
	}

	gradeAns := decoded.Answers["reliability_grade"]
	grade, err := deals.ParseGrade(gradeAns.Choice)
	if err != nil {
		return Judgment{}, fmt.Errorf("ai.JevClient.Grade parse grade: %w: %w", ErrInvalidResponse, err)
	}
	corrScore := decoded.Answers["corroboration_strength"].Score + 1
	if corrScore < 1 || corrScore > 5 {
		corrScore = 1
	}

	modelName := decoded.Model
	if modelName == "" {
		modelName = j.model
	}
	return Judgment{
		DealListingID:      snap.ListingID,
		Provider:           ProviderJev,
		ModelName:          modelName,
		PredictedGrade:     grade,
		Confidence:         gradeAns.Confidence,
		IsLegitimateProb:   decoded.Answers["is_legitimate_offer"].Noul,
		CorroborationScore: corrScore,
		Rationale:          fmt.Sprintf("TypeSafe Jev (%s) calibrated judgment on structured snapshot.", modelName),
		CreatedAt:          time.Now().UTC(),
	}, nil
}

// CheckSourceRelevance runs a fast System 1 intent check on a bounded snippet of fetched page text.
func (j *JevClient) CheckSourceRelevance(ctx context.Context, pageURL, pageText string) (SourceGateResult, error) {
	snippet := pageText
	limit := min(j.maxInputBytes, DefaultJevMaxInputBytes)
	if len(snippet) > limit {
		snippet = snippet[:limit]
	}

	decoded, err := j.sendSystemOne(ctx, "ai.JevClient.CheckSourceRelevance", jevSystemOneRequest{
		Model: j.model,
		State: fmt.Sprintf("URL: %s\n\n%s", pageURL, snippet),
		Questions: map[string]jevQuestion{
			"is_deal_source": {
				Type:         "noul",
				Instructions: "Does this public web page describe Veterans Day or military appreciation discounts, free meals, or offers?",
			},
			"source_kind": {
				Type:         "choice",
				Instructions: "Classify what kind of source page this is.",
				Criteria: map[string]string{
					"roundup":      "A list or roundup of multiple businesses offering Veterans Day deals",
					"single_venue": "An event or deal page for one specific business, restaurant, or attraction",
					"news":         "A general news article mentioning a Veterans Day offer",
					"unrelated":    "Not about Veterans Day or military appreciation deals or offers",
				},
			},
		},
	})
	if err != nil {
		return SourceGateResult{}, err
	}

	dealProb := decoded.Answers["is_deal_source"].Noul
	kind := strings.TrimSpace(strings.ToLower(decoded.Answers["source_kind"].Choice))
	switch kind {
	case "roundup", "single_venue", "news", "unrelated":
	default:
		return SourceGateResult{}, fmt.Errorf("ai.JevClient.CheckSourceRelevance: invalid source_kind %q: %w", kind, ErrInvalidResponse)
	}

	modelName := decoded.Model
	if modelName == "" {
		modelName = j.model
	}
	relevant := kind != "unrelated" && dealProb >= j.confidenceGate
	return SourceGateResult{
		Relevant:   relevant,
		Confidence: dealProb,
		Kind:       kind,
		Provider:   ProviderJev,
		Rationale:  fmt.Sprintf("TypeSafe Jev (%s) classified source as %s (%.2f).", modelName, kind, dealProb),
	}, nil
}

// JudgeOffer asks three questions about one offer. One offer per request is more reliable than
// several (see DEVLOG, 2026-11-29 trials).
func (j *JevClient) JudgeOffer(ctx context.Context, offer OfferClaim) (OfferJudgment, error) {
	const op = "ai.JevClient.JudgeOffer"
	decoded, err := j.sendSystemOne(ctx, op, jevSystemOneRequest{
		Model: j.model,
		State: offer,
		Questions: map[string]jevQuestion{
			"right_merchant": {Type: "noul", Instructions: "Is merchant the full name of the specific business that page_text says makes the offer in quote? A section heading, a category, part of a name, or a different business is not."},
			"veterans_offer": {Type: "noul", Instructions: "Does quote give veterans or military members a discount, free item, or other benefit for Veterans Day? An event open to everyone, a statement that there is no offer, or a year-round discount is not."},
			"supported":      {Type: "noul", Instructions: "Does quote state everything claimed in offer?"},
		},
	})
	if err != nil {
		return OfferJudgment{}, err
	}
	var out OfferJudgment
	for key, score := range map[string]*float64{"right_merchant": &out.RightMerchant, "veterans_offer": &out.VeteransOffer, "supported": &out.Supported} {
		answer, ok := decoded.Answers[key]
		if !ok || answer.Noul < 0 || answer.Noul > 1 {
			return OfferJudgment{}, fmt.Errorf("%s: no valid answer for %s: %w", op, key, ErrInvalidResponse)
		}
		*score = answer.Noul
	}
	return out, nil
}

// JudgeResolution scores a proposed set of edits against its cited source blocks and original evidence.
func (j *JevClient) JudgeResolution(ctx context.Context, claim ResolutionClaim) (ResolutionJudgment, error) {
	const op = "ai.JevClient.JudgeResolution"
	decoded, err := j.sendSystemOne(ctx, op, jevSystemOneRequest{
		Model: j.model,
		State: claim,
		Questions: map[string]jevQuestion{
			"edits_supported": {Type: "noul", Instructions: "Does each edit's sources explicitly state its new value for that field, without guessing or adding unstated claims?"},
			"same_offer":      {Type: "noul", Instructions: "Do the edits keep the same business and same benefit as original_evidence, rather than swapping in a different offer or a year-round discount?"},
			"fixes_problem":   {Type: "noul", Instructions: "With these edits applied, is this a legitimate Veterans Day benefit that resolves the stated problem?"},
		},
	})
	if err != nil {
		return ResolutionJudgment{}, err
	}
	var out ResolutionJudgment
	for key, score := range map[string]*float64{
		"edits_supported": &out.EditsSupported,
		"same_offer":      &out.SameOffer,
		"fixes_problem":   &out.FixesProblem,
	} {
		answer, ok := decoded.Answers[key]
		if !ok || answer.Noul < 0 || answer.Noul > 1 {
			return ResolutionJudgment{}, fmt.Errorf("%s: no valid answer for %s: %w", op, key, ErrInvalidResponse)
		}
		*score = answer.Noul
	}
	out.Confidence = min(out.EditsSupported, min(out.SameOffer, out.FixesProblem))
	return out, nil
}

func (j *JevClient) sendSystemOne(ctx context.Context, op string, payload jevSystemOneRequest) (jevSystemOneResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return jevSystemOneResponse{}, fmt.Errorf("%s marshal: %w", op, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.baseURL+jevSystemOnePath, bytes.NewReader(body))
	if err != nil {
		return jevSystemOneResponse{}, fmt.Errorf("%s build request: %w", op, err)
	}
	req.Header.Set("Authorization", "Bearer "+j.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := j.client.Do(req)
	if err != nil {
		return jevSystemOneResponse{}, fmt.Errorf("%s request: %w: %w", op, ErrProviderUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		return jevSystemOneResponse{}, providerStatusError(op, resp.StatusCode)
	}

	var decoded jevSystemOneResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, j.maxResponseBytes)).Decode(&decoded); err != nil {
		return jevSystemOneResponse{}, fmt.Errorf("%s decode response: %w: %w", op, ErrInvalidResponse, err)
	}
	return decoded, nil
}
