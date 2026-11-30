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
	DefaultAnthropicBaseURL = "https://api.anthropic.com"
	DefaultClaudeTimeout    = 15 * time.Second
	DefaultClaudeMaxTokens  = 4096
	DefaultMaxResponseBytes = 256 << 10
	claudeMessagesPath      = "/v1/messages"
)

// ClaudeConfig holds the parsed upstream metadata and token budgets for ClaudeClient.
type ClaudeConfig struct {
	BaseURL              string
	APIKey               string
	Model                string
	Timeout              time.Duration
	MaxResponseBytes     int64
	MaxOutputTokens      int
	ThinkingBudgetTokens int
}

// ClaudeClient calls Anthropic's Messages API to synthesize itineraries and structured JSON.
// Remote errors are returned explicitly.
type ClaudeClient struct {
	baseURL              string
	apiKey               string
	model                string
	maxResponseBytes     int64
	maxOutputTokens      int
	thinkingBudgetTokens int
	client               *http.Client
}

type claudeMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type claudeJSONFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

type claudeOutputConfig struct {
	Format claudeJSONFormat `json:"format"`
}

type claudeThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

type claudeTool struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	MaxUses int    `json:"max_uses,omitempty"`
}

type claudeRequest struct {
	Model     string              `json:"model"`
	MaxTokens int                 `json:"max_tokens"`
	Messages  []claudeMessage     `json:"messages"`
	System    string              `json:"system,omitempty"`
	Thinking  *claudeThinking     `json:"thinking,omitempty"`
	Tools     []claudeTool        `json:"tools,omitempty"`
	Output    *claudeOutputConfig `json:"output_config,omitempty"`
}

// DiscoveredSource is a public web page candidate returned by web search for a geographic area.
type DiscoveredSource struct {
	Title  string `json:"title"`
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

// DiscoveredSources is the typed response from DiscoverSourceURLs.
type DiscoveredSources struct {
	AreaLabel string             `json:"area_label"`
	Sources   []DiscoveredSource `json:"sources"`
}

type claudeResponse struct {
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// NewClaudeClient parses and validates ClaudeConfig into a configured ClaudeClient.
func NewClaudeClient(cfg ClaudeConfig) (*ClaudeClient, error) {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultAnthropicBaseURL
	}
	parsed, err := url.ParseRequestURI(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("ai.NewClaudeClient: base URL must be an absolute HTTP or HTTPS URL")
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("ai.NewClaudeClient: API key is required")
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("ai.NewClaudeClient: model is required")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultClaudeTimeout
	}
	maxResponse := cfg.MaxResponseBytes
	if maxResponse <= 0 {
		maxResponse = DefaultMaxResponseBytes
	}
	maxTokens := cfg.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = DefaultClaudeMaxTokens
	}
	if cfg.ThinkingBudgetTokens < 0 {
		return nil, fmt.Errorf("ai.NewClaudeClient: thinking_budget_tokens must be >= 0")
	}
	if cfg.ThinkingBudgetTokens > 0 && maxTokens <= cfg.ThinkingBudgetTokens {
		return nil, fmt.Errorf("ai.NewClaudeClient: max_output_tokens (%d) must exceed thinking_budget_tokens (%d)", maxTokens, cfg.ThinkingBudgetTokens)
	}
	return &ClaudeClient{
		baseURL:              strings.TrimRight(parsed.String(), "/"),
		apiKey:               apiKey,
		model:                model,
		maxResponseBytes:     maxResponse,
		maxOutputTokens:      maxTokens,
		thinkingBudgetTokens: cfg.ThinkingBudgetTokens,
		client:               &http.Client{Timeout: timeout},
	}, nil
}

func (c *ClaudeClient) PlanItinerary(ctx context.Context, req ItineraryRequest, candidates []deals.NavigatorDeal) (Itinerary, error) {
	base, err := (DeterministicEngine{}).PlanItinerary(ctx, req, candidates)
	if err != nil || len(base.Stops) == 0 {
		return base, err
	}

	stopsJSON, err := json.Marshal(base.Stops)
	if err != nil {
		return Itinerary{}, fmt.Errorf("ai.ClaudeClient.PlanItinerary marshal stops: %w", err)
	}

	prompt := fmt.Sprintf(
		"You are a Veterans Day Navigator assistant. Given these structured stops in %s: %s\n"+
			"Write a concise, practical 2-sentence route briefing highlighting timing tips, ID proof to bring, and any pacing advice.",
		req.Metro, string(stopsJSON),
	)

	payload := claudeRequest{
		Model:     c.model,
		MaxTokens: 220,
		Messages:  []claudeMessage{{Role: "user", Content: prompt}},
	}
	decoded, err := c.sendMessages(ctx, payload)
	if err != nil {
		return Itinerary{}, fmt.Errorf("Claude itinerary: %w", err)
	}
	if len(decoded.Content) == 0 || strings.TrimSpace(decoded.Content[0].Text) == "" {
		return Itinerary{}, fmt.Errorf("Claude itinerary: empty response content: %w", ErrInvalidResponse)
	}
	base.Provider = ProviderClaude
	base.ModelName = c.model
	base.Summary = strings.TrimSpace(decoded.Content[0].Text)
	return base, nil
}

// WithModel returns a shallow copy of ClaudeClient targeting an alternate validated model ID.
func (c *ClaudeClient) WithModel(model string) *ClaudeClient {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || trimmed == c.model {
		return c
	}
	clone := *c
	clone.model = trimmed
	return &clone
}

// ExtractJSON supplies page text as data to a tool-free, schema-constrained Messages request.
func (c *ClaudeClient) ExtractJSON(ctx context.Context, instructions, pageText string, schema json.RawMessage) (json.RawMessage, error) {
	page, err := json.Marshal(struct {
		PageText string `json:"page_text"`
	}{pageText})
	if err != nil {
		return nil, err
	}
	req := claudeRequest{
		Model: c.model, MaxTokens: c.maxOutputTokens, System: instructions,
		Messages: []claudeMessage{{Role: "user", Content: string(page)}},
		Output:   &claudeOutputConfig{Format: claudeJSONFormat{Type: "json_schema", Schema: schema}},
	}
	if c.thinkingBudgetTokens > 0 {
		req.Thinking = &claudeThinking{Type: "enabled", BudgetTokens: c.thinkingBudgetTokens}
	}
	reply, err := c.sendMessages(ctx, req)
	if err != nil {
		return nil, err
	}
	text, ok := claudeTextBlock(reply)
	if reply.StopReason != "end_turn" || !ok || !json.Valid([]byte(text)) {
		return nil, fmt.Errorf("Claude incomplete structured output (stop_reason=%q, blocks=%d, valid_json=%t): %w",
			reply.StopReason, len(reply.Content), json.Valid([]byte(text)), ErrInvalidResponse)
	}
	return json.RawMessage(text), nil
}

const discoverSourcesSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["area_label", "sources"],
  "properties": {
    "area_label": { "type": "string" },
    "sources": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "url", "reason"],
        "properties": {
          "title": { "type": "string" },
          "url": { "type": "string" },
          "reason": { "type": "string" }
        }
      }
    }
  }
}`

// DiscoverSourceURLs uses Anthropic's built-in web_search tool to find public Veterans Day
// deal roundups and local venue pages near the given coordinates.
func (c *ClaudeClient) DiscoverSourceURLs(ctx context.Context, coords deals.Coords, year int) (DiscoveredSources, error) {
	prompt := fmt.Sprintf(
		"Identify the US city/metro area near latitude %.5f, longitude %.5f. "+
			"Search the web for %d Veterans Day discounts, free meals, and military appreciation offers in that city/area. "+
			"Return up to 6 real, directly verifiable public web page URLs (local news roundups, official city/venue event pages, or VA/military lists). "+
			"Only return URLs you actually observed in web search results; never invent URLs.",
		coords.Lat, coords.Lon, year,
	)

	reply, err := c.sendMessages(ctx, claudeRequest{
		Model:     c.model,
		MaxTokens: 2048,
		Messages:  []claudeMessage{{Role: "user", Content: prompt}},
		Tools: []claudeTool{
			{Type: "web_search_20250305", Name: "web_search", MaxUses: 3},
		},
		Output: &claudeOutputConfig{
			Format: claudeJSONFormat{
				Type:   "json_schema",
				Schema: json.RawMessage(discoverSourcesSchema),
			},
		},
	})
	if err != nil {
		return DiscoveredSources{}, fmt.Errorf("Claude web discovery: %w", err)
	}
	text, ok := lastClaudeTextBlock(reply)
	if !ok || !json.Valid([]byte(text)) {
		return DiscoveredSources{}, fmt.Errorf("Claude web discovery returned incomplete output (stop_reason=%q): %w", reply.StopReason, ErrInvalidResponse)
	}
	var out DiscoveredSources
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return DiscoveredSources{}, fmt.Errorf("Claude web discovery decode: %w: %w", ErrInvalidResponse, err)
	}
	return out, nil
}

// DiscoverSourceURLsByQuery uses Anthropic's built-in web_search tool to find
// up to 10 public deal/roundup URLs matching a free-text search query.
func (c *ClaudeClient) DiscoverSourceURLsByQuery(ctx context.Context, query string, year int) (DiscoveredSources, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return DiscoveredSources{}, fmt.Errorf("%w: query is required", deals.ErrInvalidInput)
	}
	prompt := fmt.Sprintf(
		"Search the live web for public pages listing Veterans Day or military appreciation deals matching this query: %q (target year: %d). "+
			"Return up to 10 direct public https:// article, roundup, or official brand/venue URLs. "+
			"Skip login-walled social feeds and aggregator homepages; set area_label to a short label summarizing the query.",
		q, year,
	)
	reply, err := c.sendMessages(ctx, claudeRequest{
		Model:     c.model,
		MaxTokens: min(c.maxOutputTokens, 4096),
		System:    "You discover public web pages listing Veterans Day deals. Return only real URLs found via web_search, formatted strictly to the JSON schema.",
		Messages:  []claudeMessage{{Role: "user", Content: prompt}},
		Tools: []claudeTool{
			{Type: "web_search_20250305", Name: "web_search", MaxUses: 4},
		},
		Output: &claudeOutputConfig{
			Format: claudeJSONFormat{
				Type:   "json_schema",
				Schema: json.RawMessage(discoverSourcesSchema),
			},
		},
	})
	if err != nil {
		return DiscoveredSources{}, fmt.Errorf("Claude web query discovery: %w", err)
	}
	text, ok := lastClaudeTextBlock(reply)
	if !ok || !json.Valid([]byte(text)) {
		return DiscoveredSources{}, fmt.Errorf("Claude web query discovery returned incomplete output (stop_reason=%q): %w", reply.StopReason, ErrInvalidResponse)
	}
	var out DiscoveredSources
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return DiscoveredSources{}, fmt.Errorf("Claude web query discovery decode: %w: %w", ErrInvalidResponse, err)
	}
	return out, nil
}

func lastClaudeTextBlock(reply claudeResponse) (string, bool) {
	for i := len(reply.Content) - 1; i >= 0; i-- {
		if reply.Content[i].Type == "text" && strings.TrimSpace(reply.Content[i].Text) != "" {
			return reply.Content[i].Text, true
		}
	}
	return "", false
}

func claudeTextBlock(reply claudeResponse) (string, bool) {
	var text string
	found := false
	for _, block := range reply.Content {
		if block.Type == "text" {
			if found {
				return "", false
			}
			text = block.Text
			found = true
		}
	}
	return text, found
}

func (c *ClaudeClient) sendMessages(ctx context.Context, payload claudeRequest) (claudeResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return claudeResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+claudeMessagesPath, bytes.NewReader(body))
	if err != nil {
		return claudeResponse{}, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")

	client := *c.client
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return claudeResponse{}, fmt.Errorf("Claude request: %w: %w", ErrProviderUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := strings.TrimSpace(string(errBody))
		if msg != "" {
			return claudeResponse{}, fmt.Errorf("%w (%s)", providerStatusError("Claude", resp.StatusCode), msg)
		}
		return claudeResponse{}, providerStatusError("Claude", resp.StatusCode)
	}
	var decoded claudeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, c.maxResponseBytes)).Decode(&decoded); err != nil {
		return claudeResponse{}, fmt.Errorf("Claude decode response: %w: %w", ErrInvalidResponse, err)
	}
	return decoded, nil
}
