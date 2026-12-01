package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/config"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"github.com/mjsigg/raft-takehome/backend/ingest"
)

type SourceIntakeSettings struct {
	Geoapify        ingest.GeoapifyLimits
	GateProvider    ai.Provider `json:"gate_provider"`
	DefaultModel    string      `json:"default_model"`
	AvailableModels []string    `json:"available_models"`
	Timezone        string      `json:"timezone"`
	// The browser follows the server configuration for streams and child links.
	StreamSilenceSeconds int                 `json:"stream_silence_seconds"`
	ChildLinksPerRun     int                 `json:"child_links_per_run"`
	Limits               ingest.SourceLimits `json:"-"`
	Access               config.Access       `json:"-"`
	ListTimeout          time.Duration       `json:"-"`
	SubmitReadTimeout    time.Duration       `json:"-"`
	DiscoverTimeout      time.Duration       `json:"-"`
	MaxRequestBytes      int64               `json:"-"`
	BaseClaude           *ai.ClaudeClient    `json:"-"`
	YouTubeSearchEnabled bool                `json:"youtube_search_enabled"`
	YouTubeAPIKey        string              `json:"-"`
	Username             string              `json:"username"` // recorded on overrides
	Judge                ai.OfferJudge       `json:"-"`
	Gates                ai.OfferGates       `json:"-"`

	ResolveOffersMax int                    `json:"resolve_offers_max"`
	Resolver         ingest.SourceExtractor `json:"-"` // nil without a Claude key
	Events           *eventLog              `json:"-"`
}

type SourceDocumentsResponse struct {
	Enabled   bool                    `json:"enabled"`
	Timezone  string                  `json:"timezone"`
	Settings  SourceIntakeSettings    `json:"settings"`
	Prompts   ingest.SourcePrompts    `json:"prompts"`
	Documents []ingest.SourceDocument `json:"documents"`
}

type SubmitSourceRequest struct {
	URL            string `json:"url"`
	FocusMerchant  string `json:"focus_merchant,omitempty"`
	Depth          int    `json:"depth,omitempty"`
	Model          string `json:"model,omitempty"`
	BypassGate     bool   `json:"bypass_gate,omitempty"`
	OverrideReason string `json:"override_reason,omitempty"` // required with bypass_gate
	ParentID       string `json:"parent_id,omitempty"`
	FollowLinks    bool   `json:"follow_links,omitempty"`
}

type DiscoverSourcesRequest struct {
	Query    string                      `json:"query,omitempty"`
	Lat      float64                     `json:"lat,omitempty"`
	Lon      float64                     `json:"lon,omitempty"`
	Year     int                         `json:"year,omitempty"`
	Provider ingest.SocialSearchProvider `json:"provider,omitempty"`
}

type DiscoveredSourceItem struct {
	Title             string `json:"title"`
	URL               string `json:"url"`
	Reason            string `json:"reason"`
	AlreadyRegistered bool   `json:"already_registered"`
}

type DiscoverSourcesResponse struct {
	AreaLabel string                 `json:"area_label"`
	Sources   []DiscoveredSourceItem `json:"sources"`
}

func registerSourceIntake(mux *http.ServeMux, pool *pgxpool.Pool, gate ai.SourceGate, extractor ingest.SourceExtractor, maxInputBytes int, settings SourceIntakeSettings) {
	settings.YouTubeSearchEnabled = settings.YouTubeAPIKey != ""
	if settings.Timezone == "" {
		settings.Timezone = "UTC"
	}
	allowedModels := make(map[string]bool, len(settings.AvailableModels))
	for _, m := range settings.AvailableModels {
		allowedModels[m] = true
	}
	inFlight := make(chan struct{}, settings.Limits.MaxConcurrent)

	mux.HandleFunc(string(RouteListSourceDocuments), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Source intake is available on the local map only.")
			return
		}
		response := SourceDocumentsResponse{
			Enabled:   pool != nil && settings.Access != config.AccessReadOnly,
			Timezone:  settings.Timezone,
			Settings:  settings,
			Prompts:   ingest.PipelinePrompts(),
			Documents: make([]ingest.SourceDocument, 0),
		}
		if pool != nil {
			ctx, cancel := context.WithTimeout(r.Context(), settings.ListTimeout)
			defer cancel()
			docs, err := ingest.ListSourceDocuments(ctx, pool, settings.Limits.RecentDocuments)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "Could not load source documents.")
				return
			}
			annotateDocuments(ctx, pool, docs)
			response.Documents = docs
		}
		writeJSON(w, http.StatusOK, response)
	})
	mux.HandleFunc(string(RouteSubmitSourceDocument), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Source intake requires a same-origin request to the local map.")
			return
		}
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "Source intake requires the map database.")
			return
		}
		kind, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaErr != nil || kind != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "Submit the source as JSON.")
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(settings.SubmitReadTimeout))
		r.Body = http.MaxBytesReader(w, r.Body, settings.MaxRequestBytes)
		var input SubmitSourceRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "Submit one public source URL as JSON.")
			return
		}
		if input.Depth < 0 || input.Depth > 1 {
			writeError(w, http.StatusBadRequest, "depth must be 0 or 1")
			return
		}
		activeExtractor := extractor
		if requestedModel := strings.TrimSpace(input.Model); requestedModel != "" {
			if len(allowedModels) > 0 && !allowedModels[requestedModel] {
				writeError(w, http.StatusBadRequest, "unsupported model selection")
				return
			}
			if settings.BaseClaude != nil {
				activeExtractor = settings.BaseClaude.WithModel(requestedModel)
			}
		}
		target, err := ingest.ParsePublicSourceURL(input.URL)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		opts := ingest.SourceOptions{
			FocusMerchant: strings.TrimSpace(input.FocusMerchant),
			Depth:         input.Depth,
			BypassGate:    input.BypassGate,
			ParentID:      strings.TrimSpace(input.ParentID),

			FollowLinksOnly: input.FollowLinks,
			Limits:          settings.Limits,
			Judge:           settings.Judge,
			Gates:           settings.Gates,
		}
		if settings.BaseClaude != nil {
			opts.XPostFinder = settings.BaseClaude
		}
		if opts.BypassGate {
			override, err := deals.ParseOverride(input.OverrideReason, settings.Username, "", time.Now())
			if err != nil {
				writeDomainError(w, err)
				return
			}
			opts.PageOverride = &override
		}
		if opts.FollowLinksOnly && opts.Depth != 0 {
			writeError(w, http.StatusBadRequest, "only a top-level page's links can be followed")
			return
		}
		select {
		case inFlight <- struct{}{}:
			defer func() { <-inFlight }()
		default:
			writeError(w, http.StatusTooManyRequests, "Source checks are busy. Try again shortly.")
			return
		}
		// Public fetch, System 1 gate, optional System 2 extraction, and depth-1 hops use bounded budgets.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(settings.Limits.RunTimeout + settings.Limits.WriteGrace))

		// Decouple the server run from the browser tab: closing or reloading a tab stops SSE
		// delivery, while the server finishes the run (bounded by RunTimeout) and saves to Postgres.
		runCtx := context.WithoutCancel(r.Context())

		evKind := "source"
		if ingest.IsXURL(target) {
			evKind = "x_scrape"
		}
		var evID string
		if settings.Events != nil {
			evID = settings.Events.Start(r, evKind, target.String(), "starting pipeline", &RetryAction{
				Kind: evKind,
				URL:  target.String(),
			})
		}
		recordStage := func(ev ingest.StageEvent) {
			if settings.Events == nil || evID == "" || ev.Depth > 0 {
				return
			}
			st := EventRunning
			switch ev.State {
			case ingest.StageOK:
				st = EventOK
			case ingest.StageWarn:
				st = EventWarn
			case ingest.StageFail:
				st = EventError
			}
			if ev.Stage == ingest.StageDone {
				finalStatus := EventOK
				detail := ev.Summary
				if ev.Document != nil {
					switch ev.Document.Outcome {
					case ingest.SourceFetchFailed, ingest.SourceExtractionFailed:
						finalStatus = EventError
						if ev.Document.LastError != "" {
							detail = ev.Document.LastError
						}
					case ingest.SourceIrrelevant, ingest.SourceUnsupported, ingest.SourceUnavailable, ingest.SourceNoCandidates:
						finalStatus = EventWarn
					case ingest.SourceCandidates:
						detail = fmt.Sprintf("%d candidate(s) extracted", len(ev.Document.Candidates))
					}
				}
				settings.Events.Finish(evID, finalStatus, detail)
				return
			}
			settings.Events.AddStage(evID, string(ev.Stage), st, ev.Summary)
		}

		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			send, stop := openStream(w, r.Context(), settings.Limits.Heartbeat)
			defer stop()
			sendEvent := func(ev ingest.StageEvent) {
				recordStage(ev)
				if r.Context().Err() != nil {
					return
				}
				if ev.Document != nil && len(ev.Document.Candidates) > 0 {
					slice := []ingest.SourceDocument{*ev.Document}
					annotateDocuments(runCtx, pool, slice)
					ev.Document = &slice[0]
				}
				send("stage", ev)
			}
			if _, err := ingest.CheckPublicSourceStream(runCtx, pool, target, input.URL, gate, activeExtractor, maxInputBytes, opts, sendEvent); err != nil {
				slog.Error("source check failed", "url", target.String(), "error", err)
				if settings.Events != nil && evID != "" {
					settings.Events.Finish(evID, EventError, err.Error())
				}
				summary := "Could not save the source check."
				if errors.Is(err, ingest.ErrCheckInProgress) {
					summary = checkInProgressMessage
				}
				sendEvent(ingest.StageEvent{Stage: ingest.StageError, State: ingest.StageFail, Summary: summary})
			}
			return
		}

		document, err := ingest.CheckPublicSourceStream(runCtx, pool, target, input.URL, gate, activeExtractor, maxInputBytes, opts, recordStage)
		if errors.Is(err, deals.ErrInvalidInput) {
			if settings.Events != nil && evID != "" {
				settings.Events.Finish(evID, EventError, err.Error())
			}
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, ingest.ErrCheckInProgress) {
			if settings.Events != nil && evID != "" {
				settings.Events.Finish(evID, EventError, err.Error())
			}
			writeError(w, http.StatusConflict, checkInProgressMessage)
			return
		}
		if err != nil {
			slog.Error("source check failed", "url", target.String(), "error", err)
			if settings.Events != nil && evID != "" {
				settings.Events.Finish(evID, EventError, err.Error())
			}
			writeError(w, http.StatusServiceUnavailable, "Could not save the source check.")
			return
		}
		slice := []ingest.SourceDocument{document}
		annotateDocuments(r.Context(), pool, slice)
		writeJSON(w, http.StatusOK, slice[0])
	})

	mux.HandleFunc(string(RouteResolveSourceOffers), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Resolving offers requires a same-origin request to the local map.")
			return
		}
		if pool == nil || settings.Resolver == nil {
			writeError(w, http.StatusServiceUnavailable, "Resolving offers requires the map database and ANTHROPIC_API_KEY.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, settings.MaxRequestBytes)
		var input ingest.ResolveInput
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		input.SourceDocumentID = r.PathValue("id")
		select {
		case inFlight <- struct{}{}:
			defer func() { <-inFlight }()
		default:
			writeError(w, http.StatusTooManyRequests, "Source checks are busy. Try again shortly.")
			return
		}
		opts := ingest.SourceOptions{Limits: settings.Limits, Judge: settings.Judge, Gates: settings.Gates}
		if settings.BaseClaude != nil {
			opts.XPostFinder = settings.BaseClaude
		}
		run, err := ingest.BeginResolve(r.Context(), pool, input, opts)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(settings.Limits.RunTimeout + settings.Limits.WriteGrace))
		send, stop := openStream(w, r.Context(), settings.Limits.Heartbeat)
		defer stop()
		runCtx := context.WithoutCancel(r.Context())
		if err := run.Resolve(runCtx, pool, settings.Resolver, func(ev ingest.ResolveEvent) { send("resolve", ev) }); err != nil {
			slog.Error("resolve offers failed", "document", input.SourceDocumentID, "error", err)
			send("resolve", ingest.ResolveEvent{Index: -1, State: ingest.StageFail, Error: "Could not save the results."})
			return
		}
		send("resolve", ingest.ResolveEvent{Index: -1, State: ingest.StageOK})
	})

	mux.HandleFunc(string(RouteAcceptResolution), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Accepting a resolution requires a same-origin request to the local map.")
			return
		}
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "Accepting a resolution requires the map database.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, settings.MaxRequestBytes)
		var input ingest.AcceptResolveInput
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		input.SourceDocumentID = r.PathValue("id")
		updated, err := ingest.AcceptResolution(r.Context(), pool, input)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
	})

	mux.HandleFunc(string(RoutePromoteSourceCandidate), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Source promotion requires a same-origin request to the local map.")
			return
		}
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "Source promotion requires the map database.")
			return
		}
		var input ingest.PromoteInput
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		input.SourceDocumentID = r.PathValue("id")
		input.Username = settings.Username
		promoted, err := ingest.PromoteCandidate(r.Context(), pool, input)
		if err != nil {
			slog.Warn("promote failed", "document", input.SourceDocumentID, "candidate", input.CandidateIndex, "another_offer", input.AnotherOffer, "error", err)
			writeDomainError(w, err)
			return
		}
		slog.Info("promote saved", "document", input.SourceDocumentID, "candidate", input.CandidateIndex, "business", promoted.Business.ID, "override", promoted.Listing.HumanOverride != nil)
		writeJSON(w, http.StatusCreated, promoted)
	})

	mux.HandleFunc(string(RouteDiscoverSources), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Source discovery requires a same-origin local request.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, settings.MaxRequestBytes)
		var req DiscoverSourcesRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		year := req.Year
		if year == 0 {
			year = time.Now().UTC().Year()
		}
		if _, err := deals.ParseYear(year); err != nil {
			writeDomainError(w, err)
			return
		}

		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(settings.DiscoverTimeout + settings.Limits.WriteGrace))
		var (
			found ai.DiscoveredSources
			err   error
		)
		q := strings.TrimSpace(req.Query)
		switch req.Provider {
		case ingest.SearchBluesky, ingest.SearchYouTube:
			if q == "" || len(q) > 256 {
				writeError(w, http.StatusBadRequest, "Enter a city, merchant, or search phrase up to 256 bytes.")
				return
			}
			if req.Provider == ingest.SearchYouTube && !settings.YouTubeSearchEnabled {
				writeError(w, http.StatusServiceUnavailable, "YouTube discovery requires YOUTUBE_API_KEY.")
				return
			}
			client := &http.Client{
				Timeout:       settings.Limits.Fetch.Timeout,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			found, err = ingest.SearchSocialSources(r.Context(), client, req.Provider, q, year, settings.YouTubeAPIKey)
			if err != nil {
				slog.Warn("social source discovery failed", "provider", req.Provider, "error", err)
				writeError(w, http.StatusBadGateway, "The selected provider could not complete the search. Try again later.")
				return
			}
		case "":
			if settings.BaseClaude == nil {
				writeError(w, http.StatusServiceUnavailable, "Source discovery requires ANTHROPIC_API_KEY.")
				return
			}
			if q == "" {
				coords, cErr := deals.ParseCoords(req.Lat, req.Lon)
				if cErr != nil {
					writeDomainError(w, cErr)
					return
				}
				found, err = settings.BaseClaude.DiscoverSourceURLs(r.Context(), coords, year)
			} else {
				found, err = settings.BaseClaude.DiscoverSourceURLsByQuery(r.Context(), q, year)
			}
			if err != nil {
				slog.Warn("web source discovery failed", "error", err)
				writeDomainError(w, err)
				return
			}
		default:
			writeError(w, http.StatusBadRequest, "Unknown discovery provider.")
			return
		}

		// Filter to valid public URLs and check which are already registered in source_documents.
		seen := make(map[string]bool, len(found.Sources))
		cleanURLs := make([]string, 0, len(found.Sources))
		items := make([]DiscoveredSourceItem, 0, len(found.Sources))
		for _, src := range found.Sources {
			parsed, parseErr := ingest.ParsePublicSourceURL(src.URL)
			if parseErr != nil {
				continue
			}
			normURL := parsed.String()
			if seen[normURL] {
				continue
			}
			seen[normURL] = true
			cleanURLs = append(cleanURLs, normURL)
			items = append(items, DiscoveredSourceItem{
				Title:  strings.TrimSpace(src.Title),
				URL:    normURL,
				Reason: strings.TrimSpace(src.Reason),
			})
		}

		if pool != nil && len(cleanURLs) > 0 {
			rows, qErr := pool.Query(r.Context(), `
				SELECT canonical_url FROM source_documents
				WHERE canonical_url = ANY($1::text[])`, cleanURLs)
			if qErr == nil {
				registered := make(map[string]bool)
				for rows.Next() {
					var u string
					if rows.Scan(&u) == nil {
						registered[u] = true
					}
				}
				rows.Close()
				for i := range items {
					items[i].AlreadyRegistered = registered[items[i].URL]
				}
			}
		}

		writeJSON(w, http.StatusOK, DiscoverSourcesResponse{
			AreaLabel: strings.TrimSpace(found.AreaLabel),
			Sources:   items,
		})
	})

	type ScanAreaRequest struct {
		Lat          float64 `json:"lat"`
		Lon          float64 `json:"lon"`
		RadiusMeters int     `json:"radius_meters,omitempty"`
		Category     string  `json:"category,omitempty"`
		Limit        int     `json:"limit,omitempty"`
	}
	type ScanAreaResponse struct {
		Category   string                     `json:"category"`
		Total      int                        `json:"total"`
		Businesses []ingest.LocalBusinessLead `json:"businesses"`
	}

	mux.HandleFunc(string(RouteScanAreaBusinesses), func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, settings.MaxRequestBytes)
		var req ScanAreaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		coords, err := deals.ParseCoords(req.Lat, req.Lon)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		cat := strings.TrimSpace(strings.ToLower(req.Category))
		if cat == "" {
			cat = "all"
		}
		if settings.Geoapify.APIKey == "" {
			writeError(w, http.StatusServiceUnavailable, "The shop scan needs a Geoapify key (GEOAPIFY_KEY). You can still paste a business's website into Find & Add Deals.")
			return
		}
		// One search, retried once.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2*settings.Geoapify.Timeout + settings.Limits.WriteGrace + 2*time.Second))
		var evID string
		if settings.Events != nil {
			catLabel := map[string]string{
				"food_drink": "Food & Drink",
				"retail":     "Retail",
				"service":    "Service",
				"attraction": "Attraction",
				"all":        "All categories",
			}[cat]
			if catLabel == "" {
				catLabel = cat
			}
			evID = settings.Events.Start(r, "shop_scan",
				fmt.Sprintf("Finding %s (%.1f km)", catLabel, float64(req.RadiusMeters)/1000.0),
				fmt.Sprintf("searching Geoapify near %.3f, %.3f", coords.Lat, coords.Lon),
				&RetryAction{Kind: "shop_scan", Lat: coords.Lat, Lon: coords.Lon, RadiusMeters: req.RadiusMeters, Category: cat},
			)
		}
		leads, err := ingest.ScanArea(r.Context(), coords, req.RadiusMeters, cat, req.Limit, settings.Geoapify)
		if err != nil {
			slog.Warn("shop scan failed", "lat", coords.Lat, "lon", coords.Lon, "category", cat, "error", err)
			if settings.Events != nil && evID != "" {
				settings.Events.Finish(evID, EventError, err.Error())
			}
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if settings.Events != nil && evID != "" {
			settings.Events.Finish(evID, EventOK, fmt.Sprintf("mapped %d local shops", len(leads)))
		}
		if pool != nil {
			// Without this a promoted deal has no location. The scan results are still returned.
			if err := ingest.SaveScanLeads(r.Context(), pool, leads); err != nil {
				slog.Warn("could not save scanned shops", "error", err)
			}
		}

		// Cross-check discovered website URLs against registered source_documents.
		if pool != nil && len(leads) > 0 {
			urls := make([]string, 0, len(leads))
			for _, lead := range leads {
				if lead.WebsiteURL != "" {
					urls = append(urls, lead.WebsiteURL)
				}
			}
			if len(urls) > 0 {
				rows, qErr := pool.Query(r.Context(), `
					SELECT canonical_url FROM source_documents
					WHERE canonical_url = ANY($1::text[])`, urls)
				if qErr == nil {
					registered := make(map[string]bool)
					for rows.Next() {
						var u string
						if rows.Scan(&u) == nil {
							registered[u] = true
						}
					}
					rows.Close()
					for i := range leads {
						if leads[i].WebsiteURL != "" {
							leads[i].AlreadyRegistered = registered[leads[i].WebsiteURL]
						}
					}
				}
			}
		}

		writeJSON(w, http.StatusOK, ScanAreaResponse{
			Category:   cat,
			Total:      len(leads),
			Businesses: leads,
		})
	})

	mux.HandleFunc(string(RouteGeocode), func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if q == "" {
			writeError(w, http.StatusBadRequest, "query parameter q is required")
			return
		}
		var evID string
		if settings.Events != nil {
			evID = settings.Events.Start(r, "geocode", fmt.Sprintf("Geocode %q", q), "querying Nominatim", &RetryAction{Kind: "geocode", Query: q})
		}
		res, err := ingest.GeocodeArea(r.Context(), q)
		if err != nil {
			if settings.Events != nil && evID != "" {
				settings.Events.Finish(evID, EventError, err.Error())
			}
			if errors.Is(err, deals.ErrInvalidInput) {
				writeDomainError(w, err)
				return
			}
			slog.Warn("geocode failed", "query", q, "error", err)
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if settings.Events != nil && evID != "" {
			settings.Events.Finish(evID, EventOK, res.DisplayName)
		}
		writeJSON(w, http.StatusOK, res)
	})

	type EnrichSocialsRequest struct {
		URLs []string `json:"urls"`
	}
	type EnrichSocialsResponse struct {
		Socials map[string]deals.Socials `json:"socials"`
	}
	mux.HandleFunc(string(RouteEnrichSocials), func(w http.ResponseWriter, r *http.Request) {
		if !requestAllowed(settings.Access, r) {
			writeError(w, http.StatusForbidden, "Social enrichment requires a same-origin local request.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, settings.MaxRequestBytes)
		var req EnrichSocialsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		var evID string
		if settings.Events != nil {
			evID = settings.Events.Start(r, "socials",
				fmt.Sprintf("Grab socials (%d site%s)", len(req.URLs), map[bool]string{true: "", false: "s"}[len(req.URLs) == 1]),
				"scanning homepages for X / IG / FB links",
				&RetryAction{Kind: "socials", URLs: req.URLs},
			)
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(20 * time.Second))
		found := ingest.GrabBatchWebsiteSocials(r.Context(), req.URLs, settings.Limits.Fetch)
		if settings.Events != nil && evID != "" {
			xCount := 0
			for _, s := range found {
				if s.X != "" {
					xCount++
				}
			}
			settings.Events.Finish(evID, EventOK, fmt.Sprintf("found socials on %d/%d sites (%d with X)", len(found), len(req.URLs), xCount))
		}
		writeJSON(w, http.StatusOK, EnrichSocialsResponse{Socials: found})
	})
}

// openStream starts an event stream with heartbeats, so the browser can tell a slow call from a
// dead connection. send is safe to call concurrently.
func openStream(w http.ResponseWriter, clientCtx context.Context, every time.Duration) (send func(event string, payload any), stop func()) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	var mu sync.Mutex
	write := func(text string) {
		if clientCtx.Err() != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if clientCtx.Err() != nil {
			return
		}
		fmt.Fprint(w, text)
		if flusher != nil {
			flusher.Flush()
		}
	}
	done := make(chan struct{})
	var heartbeat sync.WaitGroup
	heartbeat.Add(1)
	go func() {
		defer heartbeat.Done()
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				write(": heartbeat\n\n")
			}
		}
	}()
	send = func(event string, payload any) {
		body, err := json.Marshal(payload)
		if err != nil {
			return
		}
		write(fmt.Sprintf("event: %s\ndata: %s\n\n", event, body))
	}
	return send, func() { close(done); heartbeat.Wait() }
}

// annotateDocuments adds what is worked out on read: page coverage, and how each offer relates to
// the saved deals.
func annotateDocuments(ctx context.Context, pool *pgxpool.Pool, docs []ingest.SourceDocument) {
	for i := range docs {
		docs[i].Coverage = ingest.PageCoverage(docs[i])
	}
	if pool == nil || len(docs) == 0 {
		return
	}
	rows, err := pool.Query(ctx, `
		SELECT d.business_id, d.year, d.offer_key, COALESCE(array_agg(e.evidence_url) FILTER (WHERE e.evidence_url IS NOT NULL), '{}')
		FROM deal_listings d LEFT JOIN source_evidence e ON e.deal_listing_id = d.id
		GROUP BY d.id`)
	if err != nil {
		return
	}
	defer rows.Close()

	type savedOffer struct {
		year int
		key  string
		urls []string
	}
	saved := make(map[string][]savedOffer)
	for rows.Next() {
		var bizID string
		var o savedOffer
		if rows.Scan(&bizID, &o.year, &o.key, &o.urls) == nil {
			saved[bizID] = append(saved[bizID], o)
		}
	}
	for i := range docs {
		for j := range docs[i].Candidates {
			c := &docs[i].Candidates[j]
			offers := saved[ingest.SlugifyBusinessID(c.Listing.ObservedMerchant)]
			if len(offers) == 0 {
				continue
			}
			// Another offer from the same page is new. Anything else might be the same offer.
			key := ingest.OfferKey(docs[i], *c)
			same := slices.ContainsFunc(offers, func(o savedOffer) bool { return o.key == key })
			sibling := key != deals.MainOffer && !slices.ContainsFunc(offers, func(o savedOffer) bool {
				return o.key == deals.MainOffer || !slices.Contains(o.urls, docs[i].CanonicalURL)
			})
			switch {
			case same && key != deals.MainOffer:
				c.DBMatch = ingest.DBSaved
			case same || !sibling:
				c.DBMatch = ingest.DBPossible
			}
			c.AlreadyInDB = c.DBMatch != ""
		}
	}
}

// requestAllowed applies the configured access mode. Reads stay open in read_only mode;
// anything that writes data or spends AI budget must pass.
func requestAllowed(access config.Access, r *http.Request) bool {
	if access == config.AccessReadOnly {
		return r.Method == http.MethodGet || r.Method == http.MethodHead
	}
	// The login is checked before this. The browser sends it automatically, so requests from
	// other sites are still refused.
	if access == config.AccessPassword {
		return sameOrigin(r, r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https")
	}
	if access != config.AccessLocalContainer {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(peer).IsLoopback() {
			return false
		}
	}
	// The host check also defeats DNS rebinding from a malicious page.
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return false
	}
	return sameOrigin(r, r.TLS != nil)
}

// sameOrigin refuses a request a browser sent from another site. https says how the
// browser reached the server, which behind a proxy is not how the proxy did.
func sameOrigin(r *http.Request, https bool) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		return err == nil && u.User == nil && strings.EqualFold(u.Host, r.Host) &&
			(u.Scheme == "http" && !https || u.Scheme == "https" && https)
	}
	return true
}

const checkInProgressMessage = "This URL is already being checked. Wait for that check to finish."
