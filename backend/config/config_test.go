package config_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/config"
)

func TestLoadAppYAML(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://raft:raft@localhost:5432/raft?sslmode=disable")
	t.Setenv("TYPESAFE_API_KEY", "secret-jev-key")
	t.Setenv("PORT", "9090")

	cfgPath := filepath.Join("..", "..", "config", "app.yaml")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Server.Port != 9090 {
		t.Fatalf("got port %d, want 9090 (env override)", cfg.Server.Port)
	}
	if cfg.Database.MaxConns != 10 {
		t.Fatalf("got max_conns %d, want 10", cfg.Database.MaxConns)
	}
	if cfg.AI.JevModel != "jev-latest" {
		t.Fatalf("got jev_model %q, want %q", cfg.AI.JevModel, "jev-latest")
	}
	if cfg.AI.AnthropicBaseURL != "https://api.anthropic.com" {
		t.Fatalf("got anthropic_base_url %q, want default", cfg.AI.AnthropicBaseURL)
	}
	if cfg.AI.ExtractionModel != "claude-haiku-5-5" || cfg.AI.ExtractionTimeoutSeconds != 60 {
		t.Fatalf("unexpected extraction config: model=%q timeout=%d", cfg.AI.ExtractionModel, cfg.AI.ExtractionTimeoutSeconds)
	}
	if len(cfg.AI.AvailableModels) < 2 {
		t.Fatalf("expected available_models in config, got %v", cfg.AI.AvailableModels)
	}
	if cfg.AI.MaxInputBytes != 98304 || cfg.AI.MaxOutputTokens != 8192 || cfg.AI.ThinkingBudgetTokens != 0 {
		t.Fatalf("unexpected ai budgets: %+v", cfg.AI)
	}
	if cfg.App.Timezone != "UTC" {
		t.Fatalf("got timezone %q, want UTC", cfg.App.Timezone)
	}
	if cfg.Secrets.TypesafeAPIKey != "secret-jev-key" {
		t.Fatalf("expected TypesafeAPIKey to load from env")
	}

	// Ensure secrets never leak into JSON serialization.
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if strings.Contains(string(raw), "secret-jev-key") || strings.Contains(string(raw), "postgres://") {
		t.Fatalf("secrets leaked into JSON output: %s", string(raw))
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")

	cfgPath := filepath.Join("..", "..", "config", "app.yaml")
	if _, err := config.Load(cfgPath); err == nil {
		t.Fatalf("expected error when DATABASE_URL is missing")
	}
}
