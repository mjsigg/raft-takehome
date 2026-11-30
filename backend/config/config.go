package config

import (
	"fmt"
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

type ServerConfig struct {
	Port                int      `yaml:"port" json:"port"`
	ReadTimeoutSeconds  int      `yaml:"read_timeout_seconds" json:"read_timeout_seconds"`
	WriteTimeoutSeconds int      `yaml:"write_timeout_seconds" json:"write_timeout_seconds"`
	StaticDir           string   `yaml:"static_dir" json:"static_dir"`
	LogLevel            LogLevel `yaml:"log_level" json:"log_level"`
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
	MaxOutputTokens          int      `yaml:"max_output_tokens" json:"max_output_tokens"`
	ThinkingBudgetTokens     int      `yaml:"thinking_budget_tokens" json:"thinking_budget_tokens"`
	DefaultConfidenceGate    float64  `yaml:"default_confidence_gate" json:"default_confidence_gate"`
}

type AppConfig struct {
	CurrentYear              int    `yaml:"current_year" json:"current_year"`
	Timezone                 string `yaml:"timezone" json:"timezone"`
	SeedOnStartup            bool   `yaml:"seed_on_startup" json:"seed_on_startup"`
	SimulatorIntervalSeconds int    `yaml:"simulator_interval_seconds" json:"simulator_interval_seconds"`
}

// Secrets holds sensitive runtime credentials loaded exclusively from environment variables.
// json:"-" ensures credentials never serialize into API responses.
type Secrets struct {
	DatabaseURL     string `json:"-"`
	TypesafeAPIKey  string `json:"-"`
	AnthropicAPIKey string `json:"-"`
}

// Load parses config/app.yaml and overlays environment variables as a fail-fast
// startup preflight check (parse, don't validate downstream).
func Load(path string) (Config, error) {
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
	if anthropicURLEnv := strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")); anthropicURLEnv != "" {
		cfg.AI.AnthropicBaseURL = anthropicURLEnv
	}
	if extractionModelEnv := strings.TrimSpace(os.Getenv("ANTHROPIC_EXTRACTION_MODEL")); extractionModelEnv != "" {
		cfg.AI.ExtractionModel = extractionModelEnv
	}
	if cfg.AI.TimeoutSeconds < 1 || cfg.AI.ExtractionTimeoutSeconds < 1 {
		return Config{}, fmt.Errorf("config.Load: ai timeouts must be >= 1s")
	}
	if cfg.AI.MaxInputBytes < 1024 {
		return Config{}, fmt.Errorf("config.Load: ai.max_input_bytes must be >= 1024, got %d", cfg.AI.MaxInputBytes)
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
	if cfg.AI.DefaultConfidenceGate < 0 || cfg.AI.DefaultConfidenceGate > 1 {
		return Config{}, fmt.Errorf("config.Load: ai.default_confidence_gate must be between 0 and 1, got %f", cfg.AI.DefaultConfidenceGate)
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
	if cfg.App.SimulatorIntervalSeconds < 1 {
		return Config{}, fmt.Errorf("config.Load: app.simulator_interval_seconds must be >= 1")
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
	}

	return cfg, nil
}
