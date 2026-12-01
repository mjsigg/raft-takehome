package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server   ServerConfig   `yaml:"server" json:"server"`
	Database DatabaseConfig `yaml:"database" json:"database"`
	AI       AIConfig       `yaml:"ai" json:"ai"`
	Ingest   IngestConfig   `yaml:"ingest" json:"ingest"`
	App      AppConfig      `yaml:"app" json:"app"`
	Secrets  Secrets        `yaml:"-" json:"-"`
}

type LogLevel string

const (
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

func ParseLogLevel(raw string) (LogLevel, error) {
	l := LogLevel(strings.TrimSpace(strings.ToLower(raw)))
	switch l {
	case LogDebug, LogInfo, LogWarn, LogError:
		return l, nil
	default:
		return "", fmt.Errorf("invalid log_level %q", raw)
	}
}

// Access controls who may change data or spend AI budget.
type Access string

const (
	AccessLocal          Access = "local"           // loopback peers only
	AccessLocalContainer Access = "local_container" // localhost URL; the host publishes the port on loopback
	AccessReadOnly       Access = "read_only"       // nobody; for public hosting without authentication
	AccessPassword       Access = "password"        // anyone with the shared login, which every request needs
)

// minPasswordBytes keeps a hosted login from being guessable; there is no lockout.
const minPasswordBytes = 16

func ParseAccess(raw string) (Access, error) {
	switch a := Access(strings.TrimSpace(raw)); a {
	case AccessLocal, AccessLocalContainer, AccessReadOnly, AccessPassword:
		return a, nil
	default:
		return "", fmt.Errorf("invalid server.access %q", raw)
	}
}

type ServerConfig struct {
	Access                   Access   `yaml:"access" json:"access"`
	Port                     int      `yaml:"port" json:"port"`
	ReadTimeoutSeconds       int      `yaml:"read_timeout_seconds" json:"read_timeout_seconds"`
	WriteTimeoutSeconds      int      `yaml:"write_timeout_seconds" json:"write_timeout_seconds"`
	ShutdownTimeoutSeconds   int      `yaml:"shutdown_timeout_seconds" json:"shutdown_timeout_seconds"`
	SubmitReadTimeoutSeconds int      `yaml:"submit_read_timeout_seconds" json:"submit_read_timeout_seconds"`
	ListTimeoutSeconds       int      `yaml:"list_timeout_seconds" json:"list_timeout_seconds"`
	StreamKeepaliveSeconds   int      `yaml:"stream_keepalive_seconds" json:"stream_keepalive_seconds"`
	MaxRequestBytes          int64    `yaml:"max_request_bytes" json:"max_request_bytes"`
	StaticDir                string   `yaml:"static_dir" json:"static_dir"`
	LogLevel                 LogLevel `yaml:"log_level" json:"log_level"`
}

type DatabaseConfig struct {
	MaxConns int32 `yaml:"max_conns" json:"max_conns"`
	MinConns int32 `yaml:"min_conns" json:"min_conns"`
}

type AIConfig struct {
	TypesafeBaseURL          string   `yaml:"typesafe_base_url" json:"typesafe_base_url"`
	AnthropicBaseURL         string   `yaml:"anthropic_base_url" json:"anthropic_base_url"`
	JevModel                 string   `yaml:"jev_model" json:"jev_model"`
	ClaudeModel              string   `yaml:"claude_model" json:"claude_model"`
	ExtractionModel          string   `yaml:"extraction_model" json:"extraction_model"`
	AvailableModels          []string `yaml:"available_models" json:"available_models"`
	TimeoutSeconds           int      `yaml:"timeout_seconds" json:"timeout_seconds"`
	ExtractionTimeoutSeconds int      `yaml:"extraction_timeout_seconds" json:"extraction_timeout_seconds"`
	MaxInputBytes            int      `yaml:"max_input_bytes" json:"max_input_bytes"`
	MaxResponseBytes         int64    `yaml:"max_response_bytes" json:"max_response_bytes"`
	MaxOutputTokens          int      `yaml:"max_output_tokens" json:"max_output_tokens"`
	ThinkingBudgetTokens     int      `yaml:"thinking_budget_tokens" json:"thinking_budget_tokens"`
	DefaultConfidenceGate    float64  `yaml:"default_confidence_gate" json:"default_confidence_gate"`
	OfferGate                float64  `yaml:"offer_gate" json:"offer_gate"`
	SupportHold              float64  `yaml:"support_hold" json:"support_hold"`
}

type IngestConfig struct {
	RunTimeoutSeconds      int `yaml:"run_timeout_seconds" json:"run_timeout_seconds"`
	ChildRunTimeoutSeconds int `yaml:"child_run_timeout_seconds" json:"child_run_timeout_seconds"`
	SaveTimeoutSeconds     int `yaml:"save_timeout_seconds" json:"save_timeout_seconds"`
	WriteGraceSeconds      int `yaml:"write_grace_seconds" json:"write_grace_seconds"`
	HeartbeatSeconds       int `yaml:"heartbeat_seconds" json:"heartbeat_seconds"`
	StreamSilenceSeconds   int `yaml:"stream_silence_seconds" json:"stream_silence_seconds"`
	MaxConcurrentRuns      int `yaml:"max_concurrent_runs" json:"max_concurrent_runs"`
	ChildLinksPerRun       int `yaml:"child_links_per_run" json:"child_links_per_run"`
	RecentDocuments        int `yaml:"recent_documents" json:"recent_documents"`
	ChunkMaxChars          int `yaml:"chunk_max_chars" json:"chunk_max_chars"`
	ChunkConcurrency       int `yaml:"chunk_concurrency" json:"chunk_concurrency"`
	MaxChunks              int `yaml:"max_chunks" json:"max_chunks"`

	Resolve  ResolveConfig  `yaml:"resolve" json:"resolve"`
	Fetch    FetchConfig    `yaml:"fetch" json:"fetch"`
	Geoapify GeoapifyConfig `yaml:"geoapify" json:"geoapify"`
}

// ResolveConfig bounds one "Resolve with AI" request.
type ResolveConfig struct {
	MaxOffers      int `yaml:"max_offers" json:"max_offers"`
	Concurrency    int `yaml:"concurrency" json:"concurrency"`
	LinkedMaxChars int `yaml:"linked_max_chars" json:"linked_max_chars"`
}

// FetchConfig bounds outbound public page fetches.
type FetchConfig struct {
	TimeoutSeconds               int   `yaml:"timeout_seconds" json:"timeout_seconds"`
	DialTimeoutSeconds           int   `yaml:"dial_timeout_seconds" json:"dial_timeout_seconds"`
	TLSHandshakeTimeoutSeconds   int   `yaml:"tls_handshake_timeout_seconds" json:"tls_handshake_timeout_seconds"`
	ResponseHeaderTimeoutSeconds int   `yaml:"response_header_timeout_seconds" json:"response_header_timeout_seconds"`
	MaxRedirects                 int   `yaml:"max_redirects" json:"max_redirects"`
	MaxHeaderBytes               int64 `yaml:"max_header_bytes" json:"max_header_bytes"`
	MaxPageBytes                 int64 `yaml:"max_page_bytes" json:"max_page_bytes"`
	MaxCaptionBytes              int64 `yaml:"max_caption_bytes" json:"max_caption_bytes"`
}

// GeoapifyConfig reaches Geoapify, used for trip locations and shop scans when GEOAPIFY_KEY
// is set.
type GeoapifyConfig struct {
	BaseURL        string `yaml:"base_url" json:"base_url"`
	TimeoutSeconds int    `yaml:"timeout_seconds" json:"timeout_seconds"`
}

type AppConfig struct {
	CurrentYear   int    `yaml:"current_year" json:"current_year"`
	Timezone      string `yaml:"timezone" json:"timezone"`
	SeedOnStartup bool   `yaml:"seed_on_startup" json:"seed_on_startup"`
	SeedPath      string `yaml:"seed_path" json:"seed_path"`
	// Username is recorded on human overrides. The app has no login, so it names whoever runs the
	// server. APP_USERNAME replaces it.
	Username string `yaml:"username" json:"username"`
}

// Secrets holds sensitive runtime credentials loaded exclusively from environment variables.
// json:"-" ensures credentials never serialize into API responses.
type Secrets struct {
	// Login is set only for password access.
	Login           Login  `json:"-"`
	DatabaseURL     string `json:"-"`
	TypesafeAPIKey  string `json:"-"`
	AnthropicAPIKey string `json:"-"`
	YouTubeAPIKey   string `json:"-"`
	GeoapifyAPIKey  string `json:"-"`
}

// Login is the shared account for password access.
type Login struct {
	Username string `json:"-"`
	Password string `json:"-"`
}

// Load parses config/app.yaml, applies an optional overlay file, and reads secrets from the environment as a fail-fast
// startup preflight check (parse, don't validate downstream).
func Load(path, overlayPath string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, fmt.Errorf("config.Load: config path is required")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("config.Load: read %q: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("config.Load: parse %q: %w", path, err)
	}

	if overlayPath = strings.TrimSpace(overlayPath); overlayPath != "" {
		overlay, err := os.ReadFile(overlayPath)
		if err != nil {
			return Config{}, fmt.Errorf("config.Load: read overlay %q: %w", overlayPath, err)
		}
		if err := yaml.Unmarshal(overlay, &cfg); err != nil {
			return Config{}, fmt.Errorf("config.Load: parse overlay %q: %w", overlayPath, err)
		}
	}

	if portEnv := strings.TrimSpace(os.Getenv("PORT")); portEnv != "" {
		port, err := strconv.Atoi(portEnv)
		if err != nil {
			return Config{}, fmt.Errorf("config.Load: invalid PORT %q: %w", portEnv, err)
		}
		cfg.Server.Port = port
	}

	// Server preflight checks.
	if cfg.Server.Port < 1 || cfg.Server.Port > 65535 {
		return Config{}, fmt.Errorf("config.Load: invalid server.port %d", cfg.Server.Port)
	}
	if cfg.Server.ReadTimeoutSeconds < 1 || cfg.Server.WriteTimeoutSeconds < 1 {
		return Config{}, fmt.Errorf("config.Load: server timeouts must be >= 1s")
	}
	for name, value := range map[string]int64{
		"shutdown_timeout_seconds":    int64(cfg.Server.ShutdownTimeoutSeconds),
		"submit_read_timeout_seconds": int64(cfg.Server.SubmitReadTimeoutSeconds),
		"list_timeout_seconds":        int64(cfg.Server.ListTimeoutSeconds),
		"stream_keepalive_seconds":    int64(cfg.Server.StreamKeepaliveSeconds),
		"max_request_bytes":           cfg.Server.MaxRequestBytes,
	} {
		if value < 1 {
			return Config{}, fmt.Errorf("config.Load: server.%s must be >= 1, got %d", name, value)
		}
	}
	access, err := ParseAccess(string(cfg.Server.Access))
	if err != nil {
		return Config{}, fmt.Errorf("config.Load: %w", err)
	}
	cfg.Server.Access = access
	logLevel, err := ParseLogLevel(string(cfg.Server.LogLevel))
	if err != nil {
		return Config{}, fmt.Errorf("config.Load: %w", err)
	}
	cfg.Server.LogLevel = logLevel

	// Database pool preflight checks.
	if cfg.Database.MaxConns < 1 || cfg.Database.MinConns < 0 || cfg.Database.MinConns > cfg.Database.MaxConns {
		return Config{}, fmt.Errorf("config.Load: invalid database pool bounds (min=%d, max=%d)", cfg.Database.MinConns, cfg.Database.MaxConns)
	}

	// AI preflight checks.
	if cfg.AI.TimeoutSeconds < 1 || cfg.AI.ExtractionTimeoutSeconds < 1 {
		return Config{}, fmt.Errorf("config.Load: ai timeouts must be >= 1s")
	}
	if cfg.AI.MaxInputBytes < 1024 {
		return Config{}, fmt.Errorf("config.Load: ai.max_input_bytes must be >= 1024, got %d", cfg.AI.MaxInputBytes)
	}
	if cfg.AI.MaxResponseBytes < 1024 {
		return Config{}, fmt.Errorf("config.Load: ai.max_response_bytes must be >= 1024, got %d", cfg.AI.MaxResponseBytes)
	}
	if cfg.AI.MaxOutputTokens < 128 {
		return Config{}, fmt.Errorf("config.Load: ai.max_output_tokens must be >= 128, got %d", cfg.AI.MaxOutputTokens)
	}
	if cfg.AI.ThinkingBudgetTokens < 0 {
		return Config{}, fmt.Errorf("config.Load: ai.thinking_budget_tokens must be >= 0, got %d", cfg.AI.ThinkingBudgetTokens)
	}
	if cfg.AI.ThinkingBudgetTokens > 0 && cfg.AI.MaxOutputTokens <= cfg.AI.ThinkingBudgetTokens {
		return Config{}, fmt.Errorf("config.Load: ai.max_output_tokens (%d) must exceed ai.thinking_budget_tokens (%d)", cfg.AI.MaxOutputTokens, cfg.AI.ThinkingBudgetTokens)
	}
	if cfg.AI.OfferGate <= 0 || cfg.AI.OfferGate >= 1 {
		return Config{}, fmt.Errorf("config.Load: ai.offer_gate must be between 0 and 1, got %f", cfg.AI.OfferGate)
	}
	if cfg.AI.SupportHold < 0 || cfg.AI.SupportHold > cfg.AI.OfferGate {
		return Config{}, fmt.Errorf("config.Load: ai.support_hold must be between 0 and ai.offer_gate, got %f", cfg.AI.SupportHold)
	}
	if cfg.AI.DefaultConfidenceGate < 0 || cfg.AI.DefaultConfidenceGate > 1 {
		return Config{}, fmt.Errorf("config.Load: ai.default_confidence_gate must be between 0 and 1, got %f", cfg.AI.DefaultConfidenceGate)
	}

	// Ingest preflight checks.
	for name, value := range map[string]int{
		"run_timeout_seconds":       cfg.Ingest.RunTimeoutSeconds,
		"child_run_timeout_seconds": cfg.Ingest.ChildRunTimeoutSeconds,
		"save_timeout_seconds":      cfg.Ingest.SaveTimeoutSeconds,
		"write_grace_seconds":       cfg.Ingest.WriteGraceSeconds,
		"heartbeat_seconds":         cfg.Ingest.HeartbeatSeconds,
		"stream_silence_seconds":    cfg.Ingest.StreamSilenceSeconds,
		"max_concurrent_runs":       cfg.Ingest.MaxConcurrentRuns,
		"child_links_per_run":       cfg.Ingest.ChildLinksPerRun,
		"recent_documents":          cfg.Ingest.RecentDocuments,
		"chunk_concurrency":         cfg.Ingest.ChunkConcurrency,
		"max_chunks":                cfg.Ingest.MaxChunks,
		"resolve.max_offers":        cfg.Ingest.Resolve.MaxOffers,
		"resolve.concurrency":       cfg.Ingest.Resolve.Concurrency,
		"resolve.linked_max_chars":  cfg.Ingest.Resolve.LinkedMaxChars,
	} {
		if value < 1 {
			return Config{}, fmt.Errorf("config.Load: ingest.%s must be >= 1, got %d", name, value)
		}
	}
	if cfg.Ingest.ChunkMaxChars < 256 {
		return Config{}, fmt.Errorf("config.Load: ingest.chunk_max_chars must be >= 256, got %d", cfg.Ingest.ChunkMaxChars)
	}
	if cfg.Ingest.ChildRunTimeoutSeconds >= cfg.Ingest.RunTimeoutSeconds {
		return Config{}, fmt.Errorf("config.Load: ingest.child_run_timeout_seconds (%d) must be below ingest.run_timeout_seconds (%d)", cfg.Ingest.ChildRunTimeoutSeconds, cfg.Ingest.RunTimeoutSeconds)
	}
	if cfg.Ingest.ChildRunTimeoutSeconds < cfg.AI.ExtractionTimeoutSeconds {
		return Config{}, fmt.Errorf("config.Load: ingest.child_run_timeout_seconds (%d) must cover ai.extraction_timeout_seconds (%d)", cfg.Ingest.ChildRunTimeoutSeconds, cfg.AI.ExtractionTimeoutSeconds)
	}
	if cfg.Ingest.StreamSilenceSeconds < 2*cfg.Ingest.HeartbeatSeconds {
		return Config{}, fmt.Errorf("config.Load: ingest.stream_silence_seconds (%d) must be at least twice ingest.heartbeat_seconds (%d)", cfg.Ingest.StreamSilenceSeconds, cfg.Ingest.HeartbeatSeconds)
	}

	fetch := cfg.Ingest.Fetch
	for name, value := range map[string]int64{
		"fetch.timeout_seconds":                 int64(fetch.TimeoutSeconds),
		"fetch.dial_timeout_seconds":            int64(fetch.DialTimeoutSeconds),
		"fetch.tls_handshake_timeout_seconds":   int64(fetch.TLSHandshakeTimeoutSeconds),
		"fetch.response_header_timeout_seconds": int64(fetch.ResponseHeaderTimeoutSeconds),
		"fetch.max_header_bytes":                fetch.MaxHeaderBytes,
		"fetch.max_page_bytes":                  fetch.MaxPageBytes,
		"fetch.max_caption_bytes":               fetch.MaxCaptionBytes,
		"geoapify.timeout_seconds":              int64(cfg.Ingest.Geoapify.TimeoutSeconds),
	} {
		if value < 1 {
			return Config{}, fmt.Errorf("config.Load: ingest.%s must be >= 1, got %d", name, value)
		}
	}
	if fetch.MaxRedirects < 0 {
		return Config{}, fmt.Errorf("config.Load: ingest.fetch.max_redirects must be >= 0, got %d", fetch.MaxRedirects)
	}
	for _, phase := range []int{fetch.DialTimeoutSeconds, fetch.TLSHandshakeTimeoutSeconds, fetch.ResponseHeaderTimeoutSeconds} {
		if phase > fetch.TimeoutSeconds {
			return Config{}, fmt.Errorf("config.Load: ingest.fetch phase timeouts must not exceed ingest.fetch.timeout_seconds (%d)", fetch.TimeoutSeconds)
		}
	}
	if u, err := url.ParseRequestURI(cfg.Ingest.Geoapify.BaseURL); err != nil || u.Host == "" || u.Scheme != "https" {
		return Config{}, fmt.Errorf("config.Load: ingest.geoapify.base_url has an invalid HTTPS URL %q", cfg.Ingest.Geoapify.BaseURL)
	}

	// App preflight checks.
	if cfg.App.CurrentYear < 2020 || cfg.App.CurrentYear > 2100 {
		return Config{}, fmt.Errorf("config.Load: invalid app.current_year %d", cfg.App.CurrentYear)
	}
	cfg.App.Timezone = strings.TrimSpace(cfg.App.Timezone)
	if cfg.App.Timezone == "" {
		cfg.App.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(cfg.App.Timezone); err != nil {
		return Config{}, fmt.Errorf("config.Load: invalid app.timezone %q: %w", cfg.App.Timezone, err)
	}
	// SEED_ON_STARTUP replaces app.seed_on_startup when set.
	if raw := strings.TrimSpace(os.Getenv("SEED_ON_STARTUP")); raw != "" {
		seed, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("config.Load: invalid SEED_ON_STARTUP %q: %w", raw, err)
		}
		cfg.App.SeedOnStartup = seed
	}
	if cfg.App.SeedOnStartup && strings.TrimSpace(cfg.App.SeedPath) == "" {
		return Config{}, fmt.Errorf("config.Load: app.seed_path is required when app.seed_on_startup is true")
	}

	if username := strings.TrimSpace(os.Getenv("APP_USERNAME")); username != "" {
		cfg.App.Username = username
	}
	if len(cfg.App.Username) > 80 || strings.ContainsAny(cfg.App.Username, " \t\r\n") {
		return Config{}, fmt.Errorf("config.Load: app.username must be one word of at most 80 characters, got %q", cfg.App.Username)
	}

	// Secrets preflight checks.
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return Config{}, fmt.Errorf("config.Load: DATABASE_URL environment variable is required")
	}
	cfg.Secrets = Secrets{
		DatabaseURL:     dbURL,
		TypesafeAPIKey:  strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY")),
		AnthropicAPIKey: strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")),
		YouTubeAPIKey:   strings.TrimSpace(os.Getenv("YOUTUBE_API_KEY")),
		GeoapifyAPIKey:  strings.TrimSpace(os.Getenv("GEOAPIFY_KEY")),
	}
	if cfg.Server.Access == AccessPassword {
		login := Login{Username: strings.TrimSpace(os.Getenv("APP_LOGIN_USER")), Password: os.Getenv("APP_LOGIN_PASSWORD")}
		if login.Username == "" || strings.Contains(login.Username, ":") || len(login.Password) < minPasswordBytes {
			return Config{}, fmt.Errorf("config.Load: password access needs APP_LOGIN_USER (no colon) and APP_LOGIN_PASSWORD of at least %d bytes", minPasswordBytes)
		}
		cfg.Secrets.Login = login
	}

	return cfg, nil
}
