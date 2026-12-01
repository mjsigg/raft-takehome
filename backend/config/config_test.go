package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/config"
)

func TestLoadAppYAML(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://raft:raft@localhost:5432/raft?sslmode=disable")
	t.Setenv("TYPESAFE_API_KEY", "secret-jev-key")
	t.Setenv("PORT", "9090")

	cfgPath := filepath.Join("..", "..", "config", "app.yaml")
	cfg, err := config.Load(cfgPath, "")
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
	if _, err := config.Load(cfgPath, ""); err == nil {
		t.Fatalf("expected error when DATABASE_URL is missing")
	}
}

func TestLoadRejectsInconsistentIngestLimits(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://raft:raft@localhost:5432/raft?sslmode=disable")
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "app.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, pattern, replacement string }{
		{"child outlives run", `(?m)^  child_run_timeout_seconds: .*$`, "  child_run_timeout_seconds: 100000"},
		{"child shorter than one extraction", `(?m)^  child_run_timeout_seconds: .*$`, "  child_run_timeout_seconds: 1"},
		{"silence shorter than heartbeat", `(?m)^  stream_silence_seconds: .*$`, "  stream_silence_seconds: 1"},
		{"dial outlasts fetch", `(?m)^    dial_timeout_seconds: .*$`, "    dial_timeout_seconds: 1000"},
		{"insecure geoapify endpoint", `https://api\.geoapify\.com`, "http://api.geoapify.com"},
		{"missing limit", `(?m)^  child_links_per_run: .*$`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app.yaml")
			edited := regexp.MustCompile(tc.pattern).ReplaceAllString(string(raw), tc.replacement)
			if edited == string(raw) {
				t.Fatal("test did not change the config")
			}
			if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := config.Load(path, ""); err == nil || !strings.Contains(err.Error(), "ingest.") {
				t.Fatalf("expected an ingest config error, got %v", err)
			}
		})
	}
}

func TestLoadOverlaysChangeOnlyWhatTheyList(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://raft:raft@localhost:5432/raft?sslmode=disable")
	dir := filepath.Join("..", "..", "config")
	base, err := config.Load(filepath.Join(dir, "app.yaml"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_LOGIN_USER", "demo")
	t.Setenv("APP_LOGIN_PASSWORD", "a-long-enough-password")
	for file, want := range map[string]config.Access{
		"compose.yaml": config.AccessLocalContainer, "gcp.yaml": config.AccessPassword,
	} {
		got, err := config.Load(filepath.Join(dir, "app.yaml"), filepath.Join(dir, file))
		if err != nil || got.Server.Access != want || got.Server.ListTimeoutSeconds != base.Server.ListTimeoutSeconds || got.AI.ClaudeModel != base.AI.ClaudeModel {
			t.Fatalf("%s: access %q, %v", file, got.Server.Access, err)
		}
	}
	if base.Server.Access != config.AccessLocal {
		t.Fatalf("base access = %q, want the strictest local mode", base.Server.Access)
	}
}

func TestLoadRefusesPasswordAccessWithoutAStrongLogin(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://raft:raft@localhost:5432/raft?sslmode=disable")
	dir := filepath.Join("..", "..", "config")
	for _, tc := range []struct{ name, user, password string }{
		{"no password", "demo", ""},
		{"short password", "demo", "hunter2"},
		{"no user", "", "a-long-enough-password"},
		{"colon in user", "de:mo", "a-long-enough-password"},
	} {
		t.Setenv("APP_LOGIN_USER", tc.user)
		t.Setenv("APP_LOGIN_PASSWORD", tc.password)
		if _, err := config.Load(filepath.Join(dir, "app.yaml"), filepath.Join(dir, "gcp.yaml")); err == nil {
			t.Errorf("%s: expected startup to fail", tc.name)
		}
	}
}

func TestLoadSeedOnStartupToggle(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://raft:raft@localhost:5432/raft?sslmode=disable")
	path := filepath.Join("..", "..", "config", "app.yaml")
	for raw, want := range map[string]bool{"": false, "true": true, "1": true, "false": false} {
		t.Setenv("SEED_ON_STARTUP", raw)
		cfg, err := config.Load(path, "")
		if err != nil || cfg.App.SeedOnStartup != want {
			t.Fatalf("SEED_ON_STARTUP=%q: got %v, %v; want %v", raw, cfg.App.SeedOnStartup, err, want)
		}
	}
	t.Setenv("SEED_ON_STARTUP", "yes please")
	if _, err := config.Load(path, ""); err == nil {
		t.Fatal("expected an invalid SEED_ON_STARTUP to fail startup")
	}
}
