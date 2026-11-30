package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/db"
	"github.com/mjsigg/raft-takehome/backend/ingest"
	"github.com/mjsigg/raft-takehome/backend/server"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 1. Preflight config check (parse, don't validate downstream).
	cfgPath := os.Getenv("APP_CONFIG_PATH")
	if cfgPath == "" {
		cfgPath = "../config/app.yaml"
	}
	cfg, err := config.Load(cfgPath, os.Getenv("APP_CONFIG_OVERLAY"))
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Server.LogLevel)); err != nil {
		return fmt.Errorf("set log level: %w", err)
	}
	slog.SetLogLoggerLevel(level)

	// 2. Connect to Postgres and run embedded goose migrations.
	pool, err := db.Connect(ctx, cfg.Secrets.DatabaseURL, cfg.Database)
	if err != nil {
		return fmt.Errorf("connect db: %w", err)
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool); err != nil {
		return fmt.Errorf("migrate db: %w", err)
	}
	slog.Info("database connected and migrated")

	// Runs still marked 'running' belong to a server process that no longer exists.
	if stale, err := ingest.InterruptStaleRuns(ctx, pool); err != nil {
		return fmt.Errorf("interrupt stale source runs: %w", err)
	} else if stale > 0 {
		slog.Warn("marked unfinished source runs as interrupted", "count", stale)
	}

	// 3. Seed multi-year Veterans Day dataset once if seed_on_startup is enabled and DB is empty.
	if cfg.App.SeedOnStartup {
		seedPath := cfg.App.SeedPath
		if _, statErr := os.Stat(seedPath); statErr == nil {
			summary, err := ingest.LoadSeed(ctx, pool, seedPath)
			if err != nil {
				return fmt.Errorf("load seed data: %w", err)
			}
			if summary.Skipped {
				slog.Info("seed skipped (database already populated)")
			} else {
				slog.Info("seed data loaded",
					"businesses", summary.Businesses,
					"locations", summary.Locations,
					"listings", summary.Listings,
					"evidence", summary.Evidence,
					"live_updates", summary.LiveUpdates,
				)
			}
		}
	}

	// 4. Wire AI service, SSE broker, and HTTP server from config.
	aiSvc, err := ai.NewService(cfg)
	if err != nil {
		return fmt.Errorf("init ai service: %w", err)
	}
	slog.Info("services initialized",
		"grader_provider", aiSvc.GraderProvider,
		"planner_provider", aiSvc.PlannerProvider,
		"extractor_enabled", aiSvc.Extractor != nil,
		"timezone", cfg.App.Timezone,
	)
	broker := server.NewBroker(time.Duration(cfg.Server.StreamKeepaliveSeconds) * time.Second)

	httpServer := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:      server.New(cfg, pool, aiSvc, broker),
		ReadTimeout:  time.Duration(cfg.Server.ReadTimeoutSeconds) * time.Second,
		WriteTimeout: time.Duration(cfg.Server.WriteTimeoutSeconds) * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("http server listening", "addr", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("shutting down http server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Server.ShutdownTimeoutSeconds)*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	}
}
