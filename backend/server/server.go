package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"github.com/mjsigg/raft-takehome/backend/ingest"
)

// --- Typed API Response Structs (no untyped map[string]any payloads) ---

type HealthResponse struct {
	Status          string      `json:"status"`
	CurrentYear     int         `json:"current_year"`
	Timezone        string      `json:"timezone"`
	GraderProvider  ai.Provider `json:"grader_provider"`
	PlannerProvider ai.Provider `json:"planner_provider"`
}

type MetrosResponse struct {
	Metros []deals.Metro `json:"metros"`
}

type BusinessesResponse struct {
	Businesses []deals.Business `json:"businesses"`
}

type DealsResponse struct {
	Metro *deals.Metro          `json:"metro"`
	Year  deals.Year            `json:"year"`
	Deals []deals.NavigatorDeal `json:"deals"`
}

type PlannerResponse struct {
	Metro      *deals.Metro            `json:"metro"`
	Businesses []deals.PlannerBusiness `json:"businesses"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

// New wires all HTTP and SSE routes using Go 1.22's standard ServeMux.
func New(cfg config.Config, pool *pgxpool.Pool, aiSvc ai.Service, broker *Broker) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc(string(RouteHealth), func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			writeError(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
		writeJSON(w, http.StatusOK, HealthResponse{
			Status:          "ok",
			CurrentYear:     cfg.App.CurrentYear,
			Timezone:        cfg.App.Timezone,
			GraderProvider:  aiSvc.GraderProvider,
			PlannerProvider: aiSvc.PlannerProvider,
		})
	})

	mux.HandleFunc(string(RouteMetros), func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, MetrosResponse{Metros: deals.AllMetros()})
	})

	mux.HandleFunc(string(RouteBusinesses), func(w http.ResponseWriter, r *http.Request) {
		items, err := deals.ListBusinesses(r.Context(), pool)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if items == nil {
			items = []deals.Business{}
		}
		writeJSON(w, http.StatusOK, BusinessesResponse{Businesses: items})
	})

	mux.HandleFunc(string(RouteCreateBusiness), func(w http.ResponseWriter, r *http.Request) {
		var in deals.BusinessInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		b, err := deals.ParseBusiness(in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if err := deals.UpsertBusiness(r.Context(), pool, b); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, b)
	})

	// GET /api/deals?metro=&year= (metro omitted => nationwide across all metros)
	mux.HandleFunc(string(RouteDeals), func(w http.ResponseWriter, r *http.Request) {
		var metroID deals.MetroID
		var metroMeta *deals.Metro
		if rawMetro := r.URL.Query().Get("metro"); rawMetro != "" {
			parsed, err := deals.ParseMetro(rawMetro)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			metroID = parsed.ID
			metroMeta = &parsed
		}

		yearVal := cfg.App.CurrentYear
		if rawYear := r.URL.Query().Get("year"); rawYear != "" {
			parsed, err := strconv.Atoi(rawYear)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid year query parameter")
				return
			}
			yearVal = parsed
		}
		year, err := deals.ParseYear(yearVal)
		if err != nil {
			writeDomainError(w, err)
			return
		}

		items, err := deals.ListNavigatorDeals(r.Context(), pool, metroID, year)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if items == nil {
			items = []deals.NavigatorDeal{}
		}
		writeJSON(w, http.StatusOK, DealsResponse{
			Metro: metroMeta,
			Year:  year,
			Deals: items,
		})
	})

	// GET /api/planner?metro= (metro omitted => nationwide across all metros)
	mux.HandleFunc(string(RoutePlanner), func(w http.ResponseWriter, r *http.Request) {
		var metroID deals.MetroID
		var metroMeta *deals.Metro
		if rawMetro := r.URL.Query().Get("metro"); rawMetro != "" {
			parsed, err := deals.ParseMetro(rawMetro)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			metroID = parsed.ID
			metroMeta = &parsed
		}

		businesses, err := deals.ListPlannerBusinesses(r.Context(), pool, metroID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if businesses == nil {
			businesses = []deals.PlannerBusiness{}
		}
		writeJSON(w, http.StatusOK, PlannerResponse{
			Metro:      metroMeta,
			Businesses: businesses,
		})
	})

	// POST /api/triage — persist human-in-the-loop triage decision and broadcast via SSE.
	mux.HandleFunc(string(RouteTriage), func(w http.ResponseWriter, r *http.Request) {
		var in deals.TriageInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		decision, err := deals.ParseTriageInput(in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		id, err := deals.SaveTriageDecision(r.Context(), pool, decision)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		decision.ID = id
		broker.Publish(EventTriageUpdated, decision)
		writeJSON(w, http.StatusCreated, decision)
	})

	// POST /api/live-updates — parse & record a day-of status/wait update and broadcast via SSE.
	mux.HandleFunc(string(RouteCreateLiveUpdate), func(w http.ResponseWriter, r *http.Request) {
		var in deals.LiveUpdateInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		update, err := deals.ParseLiveUpdate(in)
		if err != nil {
			writeDomainError(w, err)
			return
		}

		err = pool.QueryRow(r.Context(), `
			INSERT INTO live_updates (location_id, deal_listing_id, update_type, wait_minutes, note, reported_by)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6)
			RETURNING id::text, created_at`,
			update.LocationID, update.DealListingID, update.UpdateType,
			update.WaitMinutes, update.Note, update.ReportedBy,
		).Scan(&update.ID, &update.CreatedAt)
		if err != nil {
			writeDomainError(w, err)
			return
		}

		broker.Publish(EventLiveUpdate, update)
		writeJSON(w, http.StatusCreated, update)
	})

	// POST /api/ai/itinerary — on-demand Veterans Day plan + Google Maps deep-link.
	mux.HandleFunc(string(RouteItinerary), func(w http.ResponseWriter, r *http.Request) {
		var req ai.ItineraryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Metro != "" {
			m, err := deals.ParseMetro(string(req.Metro))
			if err != nil {
				writeDomainError(w, err)
				return
			}
			req.Metro = m.ID
		}
		year, err := deals.ParseYear(cfg.App.CurrentYear)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		candidates, err := deals.ListNavigatorDeals(r.Context(), pool, req.Metro, year)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		plan, err := aiSvc.Planner.PlanItinerary(r.Context(), req, candidates)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, plan)
	})

	// GET /api/stream — Server-Sent Events stream for live day-of updates & triage approvals.
	mux.Handle(string(RouteStream), broker)

	// Public source intake routes.
	var extractor ingest.SourceExtractor
	if aiSvc.Extractor != nil {
		extractor = aiSvc.Extractor
	}
	intakeSettings := SourceIntakeSettings{
		StreamSilenceSeconds: cfg.Ingest.StreamSilenceSeconds,
		ChildLinksPerRun:     cfg.Ingest.ChildLinksPerRun,
		Limits:               ingest.SourceLimitsFromConfig(cfg.Ingest),
		Access:               cfg.Server.Access,
		ListTimeout:          time.Duration(cfg.Server.ListTimeoutSeconds) * time.Second,
		SubmitReadTimeout:    time.Duration(cfg.Server.SubmitReadTimeoutSeconds) * time.Second,
		DiscoverTimeout:      time.Duration(cfg.AI.ExtractionTimeoutSeconds) * time.Second,
		MaxRequestBytes:      cfg.Server.MaxRequestBytes,
		GateProvider:         aiSvc.GraderProvider,
		DefaultModel:         cfg.AI.ExtractionModel,
		AvailableModels:      cfg.AI.AvailableModels,
		Timezone:             cfg.App.Timezone,
		BaseClaude:           aiSvc.Extractor,
		Username:             cfg.App.Username,
		Judge:                aiSvc.OfferJudge,
		Gates:                ai.OfferGates{Hold: cfg.AI.OfferGate, SupportWarn: cfg.AI.OfferGate, SupportHold: cfg.AI.SupportHold},
		ResolveOffersMax:     cfg.Ingest.Resolve.MaxOffers,
	}
	if aiSvc.Extractor != nil {
		intakeSettings.Resolver = aiSvc.Extractor.WithModel(cfg.AI.ClaudeModel)
	}
	registerSourceIntake(mux, pool, aiSvc.SourceGate, extractor, aiSvc.MaxInputBytes, intakeSettings)

	mux.Handle("/api/", http.NotFoundHandler())

	// Serve compiled React SPA when static_dir exists.
	if cfg.Server.StaticDir != "" {
		if info, err := os.Stat(cfg.Server.StaticDir); err == nil && info.IsDir() {
			fs := http.FileServer(http.Dir(cfg.Server.StaticDir))
			mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" || r.URL.Path == "/index.html" {
					w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
				}
				fs.ServeHTTP(w, r)
			}))
		}
	}

	// Every mutating route, including AI ones, follows the configured access mode and body limit.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !requestAllowed(cfg.Server.Access, r) {
				writeError(w, http.StatusForbidden, "Changes are not available here.")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, cfg.Server.MaxRequestBytes)
		}
		mux.ServeHTTP(w, r)
	})
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, deals.ErrUnsupportedMetro),
		errors.Is(err, deals.ErrInvalidInput),
		errors.Is(err, deals.ErrInvalidTriage):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ingest.ErrSourceNotFound),
		errors.Is(err, ingest.ErrCandidateNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ai.ErrRateLimited):
		writeError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, ai.ErrProviderUnavailable),
		errors.Is(err, ai.ErrInvalidResponse):
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}
