# Devlog — raft-takehome

## 2026-11-29 — Run Lifecycle, Config, Pipeline Stages (Pick Up Here)

Branch `source-run-lifecycle`, not pushed. `main` is also 2 commits ahead of GitHub, which has only the docs. Architecture and known gaps: [decisions.md](playbook/architecture/decisions.md).

### Scope
This is a take-home judged on design and tradeoffs. Prefer small fixes a reviewer can see over more infrastructure. Run-log tables, more config knobs, and request hardening were deliberately skipped. Staying local for a few more features; GCP comes later.

### Done
- **Stuck runs:** runs are recorded before work starts, with run, child, and silence timeouts, heartbeats, and an `interrupted` state. Child cards are separate and nested. Why the original server process stopped is unknown.
- **Config:** settings, timeouts, and endpoints moved to YAML with overlays. Pool sizes and log level are now applied. `server.access` makes intake work in Docker.
- **Pipeline:** `source_pipeline.go` stage procedures, one saved issue list, and a trace test for 23 endings. A rejected section once lost 23 merchants while the run showed green; that can no longer happen silently.
- **Small fixes:** metro dropdown field names, local-shop crawl outcome check, year inference, prompt display, promote counts.
- **Makefile:** `make up`, `up-ai`, `run`, `run-ai`, `down`, `logs`, `db`, `build`, `test`.

### Verified
- Vet, race tests, frontend build, and database tests on a throwaway Postgres.
- Clean no-key Compose start. Live run with keys on military.com (176 candidates, 3 child links) and The Alamo, and promotion of 3 deals, all in the browser **before** the stage restructure and issue list.

### Not verified
- The restructured pipeline and issue list against real Claude or in the browser.
- A server dying mid-run as seen in the browser, the seed file, and `make run` / `make run-ai`.
- The dev database still has schema 9; the first start applies migrations 010 and 011.

### Environment notes
- Test stack: Compose project `raft-verify` on ports 8090 and 5545, with keys, running the code from before the stage restructure. Rebuild with `make up-ai COMPOSE_PROJECT_NAME=raft-verify APP_PORT=8090 POSTGRES_PORT=5545`. Remove it and its data with `docker compose -p raft-verify down -v`. Its military.com result predates issues and will be reused; use a gate bypass or a fresh stack for a live check.
- An old `map-poc` process (PID 69045) holds port 8080.

### Next Steps
1. **Grounding:** match the merchant ignoring case and quote style, and accept a name just before the quote without crossing into another listing. On single-venue pages, anywhere on the page. Then label about 20 offers as an answer key and run live once.
2. **Location (optional, never required):** null coordinates, planner includes unplaced businesses, a "Location not stated" group, and an optional place-on-map click at promotion.
3. **Seed data** on first launch, with sample data labeled and unsourced listings removed.
4. **Bulk promote:** hold deals missing year, category, or scope instead of guessing.
5. **Second view:** show reliability grades and a multi-year participation grid.
6. **Submit:** push, clean `docker compose up --build`, invite the five reviewers, optional demo video.

---

## 2026-11-29 — Go Architecture Cleanup & Playbook Bookmark

### Completed
- **Overpass adapter split (`backend/places/`):** Split `nearby.go` into `places/places.go` (domain contract `Place`, `Category`, `NearbyResult`, `ParseCenter`, geo helpers) and `places/overpass.go` (`OverpassConfig`, `NewOverpass` / `NewOverpassWithConfig`, named private `overpassResponse`/`overpassElement`, and `parseOverpassResponse`). Verified `go vet`, `go build`, and `./places/...` + `./server/...` tests pass.
- **AI package cleanup (`backend/ai/` → `backend/deals/`):**
  - Added flat package sentinel errors (`ErrRateLimited`, `ErrProviderUnavailable`, `ErrInvalidResponse`) in `ai/ai.go`, wrapped them in `claude.go` and `jev.go`, mapped them to HTTP `429`/`502` in `server/server.go`, and added unit tests in `ai/claude_json_test.go`.
  - Simplified `ModelTier` (`system1_jev` / `system2_claude` / `deterministic_fallback`) to `Provider` (`jev` / `claude` / `deterministic`) across `ai/`, `server/`, `main.go`, and `003_ai_and_triage.sql`.
  - Removed `ai/store.go` (dropped unused `SaveJudgment`, moved `TriageDecision` / `ParseTriageInput` to `deals/triage.go`, `SaveTriageDecision` to `deals/store.go`, and `TestParseTriageInput` to `deals/deals_test.go`), leaving `ai/` stateless with zero Postgres dependencies.
  - Verified `go test -v ./ai/... ./deals/... ./config/...`, `go vet ./...`, and `go build ./...` pass.
- **Unified server binary & capability-first `config/app.yaml`:**
  - Adopted capability-first config layout (`server`, `database`, `ai`, `places`, `app`) in `config/app.yaml` and added `ai.extraction_model` + `ai.extraction_timeout_seconds` (with optional `ANTHROPIC_BASE_URL` / `ANTHROPIC_EXTRACTION_MODEL` overrides) to `backend/config/config.go` and `config_test.go`.
  - Wired `Extractor` inside `ai.NewService(cfg)` and extracted `registerMapRoutes` in `backend/server/map_poc.go` so `server.New` serves all routes (`/api/places/nearby`, `/api/offers/veterans-day-2026/nearby`, `/api/source-documents` plus core `/api/*` and `/api/stream`).
  - Merged `backend/cmd/map-poc/main.go` into the single root `backend/main.go` wired from `config.Load` + `places.NewOverpassWithConfig`, and consolidated all HTTP routes into `backend/server/routes.go`. Verified `go vet`, `go build`, and all `go test ./...` packages pass.
- **End-to-end 4-step Source Intake & AI Budgets (`config/`, `ai/`, `ingest/`, `server/`, `db/`):**
  - Added provider-wide AI budgets (`max_input_bytes`, `max_output_tokens`, `thinking_budget_tokens`) to `config/app.yaml`, `backend/config/config.go`, `ai/jev.go`, and `ai/claude.go` (including optional extended-thinking support).
  - Added System 1 `SourceGate` (`CheckSourceRelevance`) implemented by `JevClient` and `DeterministicEngine` fallback, wired into `ingest/source_intake.go` before Claude extraction, and persisted via `006_source_gate.sql` (`'irrelevant'` outcome + `gate_provider`, `gate_confidence`, `gate_kind`).
  - Built 3-phase `ingest/promote.go` (`PromoteCandidate` → `loadSourceCandidate` → `buildDealFromCandidate` → `savePromotedDeal`) with unit tests and wired `POST /api/source-documents/{id}/promote` in `server/routes.go` + `server/source_intake.go`.
  - Verified `go vet ./...`, `go build -buildvcs=false ./...`, and all 6 test packages pass.
- **Live Jev + Claude 5.5 Pipeline, TUI Modal & Deals-Only Map:**
  - Updated `backend/ai/jev.go` to TypeSafe's live `/v1/systemone` (`state` + `questions` → `answers`) contract and verified live `jev-1.14.0` classification (`news.va.gov` → `roundup` 99%, `example.com` → `unrelated` 1%).
  - Updated `config/app.yaml` to `claude-haiku-5-5` / `claude-sonnet-5-5` / `claude-opus-5-5` with `max_output_tokens: 8192` and global `app.timezone: UTC`.
  - Added immutable `cleaned_text` + `content_hash` caching (`007_source_content_cache.sql`), `last_error` persistence (`008_source_error.sql`), per-stage SSE streaming on `POST /api/source-documents`, per-candidate computed states (`complete` / `incomplete` / `error` + `missing_fields`), depth-1 anchor follow-up (`detail_url` + `focus_merchant`), and inline click-to-edit promotion overrides.
  - Built the full-focus centered 2-pane TUI Source Intake modal (`frontend/src/source-intake.tsx`) with settings cog (`⚙`), runtime TypeScript boundary parsers, and `ErrorBoundary` (`frontend/src/error-boundary.tsx`).
  - Removed the Overpass nearby-places POC (`backend/places/`, `server/map_poc.go`, `frontend/src/veterans-day.tsx`) and wired `frontend/src/main.tsx` directly to tracked Postgres deals (`GET /api/deals`, `GET /api/metros`, `GET /api/planner`, `POST /api/ai/itinerary`).
- **Global Playbook:** Added `~/workspace/first-mate/playbook/coding/go-conventions.md` and linked it from `~/workspace/first-mate/playbook/index.md`.

### Next Steps (superseded)
1. **Multi-year baseline seed (`data/seed_deals.json`):** Add a crisp reproducible multi-year Veterans Day dataset (2021–2026) across San Antonio, San Diego, and Norfolk so the map, Planner streaks, and AI Itinerary are rich out of the box on `docker compose up --build`.
2. **Retire legacy hardcoded scrapers:** Remove `va_news.go`, `va_news_store.go`, `san_antonio_offers.go`, and `cmd/ingest-va-news/` now that generic source intake + promotion handles all URLs.
3. **Containerize & submit:** Add `Dockerfile` + `app` service to `docker-compose.yml`, verify full `docker compose up --build`, and write `README.md`.

---

## 2026-11-28 — Public Source URL Intake

- Added the local Sources panel and a public-page registry. The generic route uses Claude structured JSON with local excerpt validation. The curated importer remains separate.
- The live VA News and Alamo pages fetched and registered with extraction unavailable because the server had no Claude key. Reloading the panel restored both records. Rechecking the VA page reused its document ID. Controlled model and PostgreSQL fixtures verified draft review JSON, nulls for unknown fields, and last extraction surviving a failed recheck.

## 2026-11-28 — San Antonio Veterans Day Batch Import

- The deterministic batch imported the Alamo Exhibit and Six Flags Fiesta Texas from their venue-specific event pages. It retained the VA News Zoo draft. The import normalizes merchant names and checks local scope separately before writing.
- Verified that a rerun reused all listing and evidence IDs. A rerun in the verification database preserved reviewer status and wording. The map API returned three offers downtown, one in a search northwest of the center, and zero in Dallas.

## 2026-11-28 — Discovery Completion Logs and Dallas Check

- Added outcome, duration, HTTP status, candidate and pin counts, and cap flags to discovery completion records. Tracked deals separately report empty results, a disabled database, and database failures.
- A downtown Dallas-area browser search received an Overpass timeout remark after 9.49 seconds. The local endpoint returned 502. The tracked-deal request returned zero saved deals in 1 ms. A bounded San Antonio comparison also received an Overpass timeout remark (9.41 seconds). See the map logging notes (in git history).

## 2026-11-28 — Persisted VA News Offer on the Map

- Imported the unverified San Antonio Zoo listing and its exact VA News evidence into an isolated local Postgres instance. A retry reused the same IDs. In a copy of the database, a retry preserved a simulated reviewer's updated status and wording.
- Added the optional Veterans Day 2026 overlay for the displayed 20-mile search area. The Zoo pin uses OpenStreetMap way 78490961. The eligibility, reported month, ID note, and evidence link appear in the offer card.

## 2026-11-28 — VA News Ingestion

- Verified the 2026 roundup and San Antonio Zoo listing draft against live WordPress responses. VA News says ID is required and leaves the proof type unspecified. The evidence and draft are review-only JSON. See the first source decision (in git history).
- A broad `go mod tidy` resolved an unrelated test dependency requiring Go 1.25 and bumped the module directive. Restored Go 1.22, kept the direct HTML parser dependency, and verified tests, vet, and builds with `GOTOOLCHAIN=local`.

## 2026-11-28 — Database-Free Place Discovery Map

- Built the San Antonio Leaflet map and the Go places endpoint under an opt-in entry point. The browser keeps its previous pins during a refresh and shows capped, incomplete, empty, and failed states.
- A direct 20-mile Overpass `around` query timed out. A bounding-box query followed by an exact distance check in Go returned 194 pins across all six categories in 3.58 seconds. The query strategy, endpoint override, and run commands are in the map POC decision (in git history).

## 2026-11-28 — Core Go Backend Foundation (DB, Domain `deals/`, Helm-Style `config/`, HTTP Server)

### Completed
- **Go-idiomatic flat package layout (no MVC):** Dropped horizontal `models/`/`controllers/`/`services/` layers in favor of domain/capability packages (`db/`, `deals/`, `config/`, `server/`, `main.go`).
- **Database layer (`backend/db/`):**
  - Added `backend/go.mod` (Go 1.22, `pgx/v5`, `goose/v3`, `yaml.v3`) and `backend/db/db.go` (`Connect` + `Migrate` via `//go:embed migrations/*.sql`).
  - Wrote `backend/db/migrations/001_core_deals.sql` with 3 normalized core tables: `businesses` (semantic `TEXT` PK), `locations` (`UUID` PK, physical pins), and `deal_listings` (`UUID` PK, domain-general `time_window` + `fulfillment`, partial unique indexes for chain-wide vs. branch overrides).
- **Domain package (`backend/deals/`):**
  - `deals.go` (top-down layout: hero structs `Business`, `Location`, `Listing`, `NavigatorDeal`, `PlannerBusiness` at top, `Parse*` boundary constructors in middle, defined string/int enums + `ErrInvalidInput` below).
  - `metros.go` (`MetroID` constants `MetroSanAntonio`, `MetroSanDiego`, `MetroNorfolk`, `AllMetros()`, `ParseMetro()` with `ErrUnsupportedMetro`).
  - `scoring.go` (`ComputeReliability()` deterministic 0–100 score + 4-tier `Confirmed`/`Likely`/`Possible`/`Unsure` grade).
  - `store.go` (explicit `pgx` upserts + nationwide/metro-filtered `ListNavigatorDeals` & `ListPlannerBusinesses`).
  - `deals_test.go` (unit tests for parsing, metros, sentinel errors, and reliability scoring).
- **Helm-style runtime config (`config/` + `backend/config/`):**
  - Consolidated to a single `config/app.yaml` strictly for runtime/ops knobs (`server`, `database`, `ai`, `app`) — keeping domain data (`metros`) and business rules (`scoring`) inside `backend/deals/`.
  - Added `.env.example` and `backend/config/config.go` (`config.Load` preflight parser with isolated `cfg.Secrets` marked `json:"-"` + `config_test.go`).
- **HTTP server & local Postgres:**
  - Added `backend/server/server.go` (Go 1.22 `http.ServeMux`: `GET /api/health`, `GET /api/metros`, `GET /api/deals`, `GET /api/planner` defaulting to nationwide when `?metro=` is omitted, `errors.Is` → HTTP 400 mapping, static SPA serving) and `backend/main.go` (top-down preflight → connect → migrate → serve → graceful shutdown).
  - Added `docker-compose.yml` with `postgres:16-alpine` healthcheck and persistent volume.
- **Global playbook update:** Added Rule #5 (**Composition Over Inheritance**) to `~/workspace/first-mate/playbook/coding/preferences.md` and `index.md`.
- **Verification:** `CGO_ENABLED=0 go build -buildvcs=false ./... && go test -v ./... && go vet ./...` passes cleanly across all packages.

### Next Steps
1. Add `002_evidence_and_live.sql` (`source_evidence`, `live_updates`), multi-year seed dataset (`data/seed_deals.json`), and `backend/ingest/` (seed loader + atypical-source contract parser + live day-of simulator) wired into `main.go`.
2. Add `003_ai_and_triage.sql` (`ai_judgments`, `triage_decisions`, projection views) and `backend/ai/` (System 1 TypeSafe Jev + System 2 Anthropic Claude + deterministic zero-key fallback + HITL triage).
3. Add `/api/stream` SSE broker and write/triage/AI endpoints in `backend/server/`.
4. Build React/TS frontend (`frontend/`): KPI strip + Leaflet map with Google Maps deep-link + Planner matrix/chart + Live Navigator & HITL Triage panel.
5. Add `Dockerfile` + `app` service to `docker-compose.yml`, verify full `docker compose up --build` end-to-end, add GitHub Actions CI, write `README.md`, and grant read access to RAFT reviewers.

---

## 2026-11-27 — Target Pivot & Repo Initialization (`Veterans Day Planner & Navigator`)

### Context
- Pivoted the RAFT Full Stack Tech Challenge target to **Veterans Day Planner & Navigator** — stronger mission alignment with RAFT (defense/military community), a crisp Planner vs. Live Navigator workflow, and a natural fit for contract-conforming ingestion agents + System 1 (Jev) confidence gating + System 2 (Claude) route/conflict synthesis + live SSE updates.
- Initialized private GitHub repo (`https://github.com/mjsigg/raft-takehome`) for remote development.

### Locked-In Decisions
- **Concept & Headliner:** **Veterans Day Planner & Navigator** — *"Know which businesses reliably honor Veterans Day — and navigate live day-of deals, wait times, and newly discovered offers with AI-assisted verification."*
- **Target Metros (configurable in `config/metros.yaml`):** San Antonio TX, San Diego CA, Norfolk VA.
- **Topology:** 2-container Docker Compose (`postgres` + `app` Go server serving `/api/*`, `/api/stream` SSE, and compiled React `dist/` on `:8080`, avoiding an unnecessary Nginx proxy layer).
- **Repo & Config Convention:** Flat `backend/` (`go.mod`, `main.go`, `models/`, `config/`, `db/`, `ingest/`, `analytics/`, `ai/`, `api/`), `frontend/`, root `config/*.yaml` (`metros.yaml`, `sources.yaml`, `grading.yaml` — K8s `ConfigMap`-style), `.env.example` (K8s `Secret`-style), and `data/` (bundled seed data).
- **Data Strategy (Multi-Source ETL → Base Tables → Projections):** National franchises + local businesses + social media corroborations + atypical day-of source intake → immutable base tables (`businesses`, `deal_sightings`, `source_evidence`, `live_updates`, `ai_judgments`, `triage_decisions`) → PostgreSQL projection views (`v_business_reliability`, `v_live_navigator_feed`) + live SSE stream (`/api/stream`).
- **Analytics & Reliability Grading:** 4-tier scale (`Confirmed` | `Likely` ≥3 yrs | `Possible` 1–2 yrs | `Unsure`) backed by a `0–100` reliability score (multi-year streak consistency + recency + source diversity - conflict penalties).
- **UI:** Executive KPI Strip + 3 linked views:
  1. **Interactive Navigator Map** (zero-key Leaflet/OSM + one-click **"Navigate in Google Maps"** deep-link handoff + pulsing live SSE updates).
  2. **Planner Reliability Matrix & Analytics** (Recharts multi-year consistency chart + drill-down table with 2021–2025 streaks, reliability scores, ID requirements, corroborations).
  3. **Live Navigator Feed & Agent HITL Triage Panel** (SSE stream + atypical-source contract-conformance intake + Jev confidence bars + human Approve/Flag/Edit/Reject controls + Claude itinerary builder).
- **AI + HITL:** Atypical-source contract-conformance agent → System 1 **TypeSafe Jev** (`jev-latest` calibrated grading & confidence gate) → Human Triage Queue → System 2 **Anthropic Claude** (conflict reconciliation & Veterans Day itinerary optimization), with deterministic zero-key fallback.
- **Ops & Cadence:** Local Docker Compose + GitHub Actions CI + thorough `README.md`; optional GCP Cloud Run deploy after local v1 is solid. Building collaboratively step-by-step.

### Next Steps
1. Build base config layer (`config/{metros,sources,grading}.yaml`, `.env.example`, `backend/go.mod`, `backend/config/config.go` + tests) and walk through together.
2. Design core `models/` contracts (`Business`, `DealOffer`, `DealSighting`, `SourceEvidence`, `LiveUpdate`, `ReliabilityGrade`) using "parse, don't validate".
3. Build PostgreSQL schema/migrations + projection views + historical multi-year seed dataset (`data/seed_deals.jsonl.gz`) + live SSE simulator/feed.
4. Build Go backend (`db`, `ingest`, `analytics`, `ai` [contract agent + Jev + Claude + fallback], `api` + SSE).
5. Build React/TS frontend (KPI strip + Leaflet map with Google Maps deep-link + Planner matrix/chart + Live Navigator & HITL Triage panel).
6. Verify full `docker compose up --build` end-to-end + write `README.md` with architecture & tradeoffs + grant GitHub read access to RAFT reviewers.
