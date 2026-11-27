---
summary: Locked-in architecture, domain hypothesis, data pipeline, UI views, AI HITL contract, and delivery plan for raft-takehome.
tags: [architecture, stack, birds, go, react, postgres, claude, sse]
---

# Architecture & Stack Decisions (Locked In)

## 1. Concept & Hypothesis
- **Project:** Urban Bird Migration × Cultural Events Analyzer (*working name TBD*).
- **Headliner:** *"How do dense urban events reshape bird migration — and how do we tell real ecological shifts apart from human observer bias?"*
- **Core Question:** Do major cultural events (**Lunar New Year**, **Mid-Autumn Festival**) measurably shift bird sightings and migration patterns around urban Chinatowns over time—or are observed spikes driven by **human observer foot-traffic bias** or **fireworks disturbance** (tested against **July 4th** as a control event)?
- **5 Pre-Seeded North American Chinatowns (spanning migratory flyways):**
  1. **San Francisco** Chinatown (Pacific Flyway)
  2. **New York City** Chinatown (Atlantic Flyway)
  3. **Chicago** Chinatown (Mississippi Flyway)
  4. **Houston** Asiatown / Chinatown (Central/Mississippi Flyway)
  5. **Los Angeles** Chinatown (Pacific Flyway)

## 2. Tech Stack & Topology
- **2-Container Topology (Docker Compose):**
  1. **`postgres`** (PostgreSQL 16 with healthcheck, persistent volume, and startup SQL migrations).
  2. **`app`** (Go 1.22 server serving both `/api/*` + `/api/stream` SSE and the compiled React static bundle on `:8080` — avoiding an unnecessary Nginx proxy layer while keeping deployment simple and Cloud Run–ready).
- **Backend:** **Go 1.22** (`net/http` stdlib router + `pgx/v5` connection pool), following `~/workspace/first-mate/playbook/coding/preferences.md`:
  - Parse, don't validate (boundary constructors return typed domain structs).
  - Explicit returns & errors as values (`(T, error)`).
  - Procedural top-down entry points (`main` / handlers) with Carmack-style linear co-located functions and type-named constructors.
- **Frontend:** **TypeScript + React 18 + Vite + Tailwind CSS**, `TanStack Query`, **Leaflet** (interactive map), **Recharts** (Day-0 timeline chart), native `EventSource` (SSE).
- **CI:** **GitHub Actions** (Go test, React build, Docker build). Optional **GCP Cloud Run** deployment after local v1 is solid.
- **Working Cadence:** Collaborative step-by-step build — walk through each architectural decision, data contract, and layer together rather than bulk-generating unattended.

## 3. Data Ingestion (Hybrid ETL → Base Tables → Projections)
- **Extract:**
  - **Historical Pre-Seed (2019–2025):** Real bird observation data fetched from **GBIF Occurrence API** (`taxonKey=212`, zero auth) / **iNaturalist API v1** (`taxon_id=3`, zero auth) around the 5 Chinatowns, bundled as a reproducible seed file (`data/seed_observations.jsonl.gz`) so `docker compose up --build` loads immediately without rate-limit risk.
  - **Live Stream (Bonus):** Background Go goroutine gently polling iNaturalist for newest bird sightings (`taxon_id=3`), parsing into domain types, persisting to Postgres, and broadcasting over **SSE** (`/api/stream`).
- **Transform & Load:** Strict Go boundary parser (`Observation(raw) (Observation, error)`) normalizes coords/dates, computes Haversine `distance_km` from site center, assigns taxonomic guild, and idempotently batch-upserts into base tables (`observations`, `sites`, `cultural_events`).
- **Projections:** PostgreSQL views (`v_daily_site_metrics`, `v_event_aligned_observations`) project immutable base tables into analysis-ready slices without duplicating mutable copies, allowing future corroborating sources (weather, AQI, noise) to join cleanly.

## 4. Non-Trivial Analytics Engine (Go + PostgreSQL)
- **Day-0 Event Alignment:** Aligns observations `T-21` to `T+21` days around each year's exact lunar/calendar event date (2019–2025), comparing the **event window** (default `±7 days`, user-configurable) against the surrounding **seasonal baseline** (`±15..35 days`).
- **Statistical Lift & Consistency:** Computes % lift/drop, z-score, sample size (`n`), and year-over-year consistency (`k/7 years` in the same direction).
- **Observer-Effort Normalization:** Computes observer-effort ratio, sightings per active observer-day, and relative species share (%) so users can toggle *Raw* vs. *Effort-Normalized* to audit human foot-traffic bias.
- **Taxonomic Grouping & Spatial Shift:** Groups observations into **Large Birds** (Raptors, Herons/Egrets, Gulls/Terns, Corvids, Waterfowl/Pelicans) vs. **Songbirds/Other**, and computes median **distance-from-neighborhood-center (`Δ km`)** shift during event vs. baseline.

## 5. UI Representations (KPI Strip + 3 Linked Views)
0. **Executive KPI Strip:** Event Lift %, Z-Score, YoY Consistency, Median Distance Shift (`Δ km`), Observer-Effort Ratio.
1. **Interactive Geospatial Map (Leaflet):** Selected Chinatown + concentric radius rings + median-distance shift ring, sightings colored by event-window vs. baseline (or bird guild), plus pulsing markers for incoming live SSE sightings.
2. **Day-0 Event-Overlay Timeline Chart (Recharts):** Multi-year aligned curve (`T-21` to `T+21`) with shaded event window, baseline band, *Raw vs. Effort-Normalized* toggle, and *July 4th Control* overlay toggle.
3. **Species & Guild Lift Drill-Down Table + Live Sightings Feed:** Ranked by lift, z-score, YoY consistency, and distance shift with inline bars; clicking a guild/species cross-filters the map & chart and scopes the AI panel.

## 6. AI Insight Layer (System 1 Jev + System 2 Claude) & Human-in-the-Loop (HITL)
- **System 1 — TypeSafe Jev (`jev-latest`, `POST https://api.typesafe.ai/v1/systemone`):** Fast, parallel, typed judgments on the computed `AnalysisSnapshot`:
  - `verdict` (`choice`: `ecological_shift | observer_bias_artifact | fireworks_disturbance | inconclusive`) → calibrated probabilities + confidence.
  - `observer_bias_likely` (`noul`: `0–1`).
  - `signal_strength` (`score`: `1–5`).
- **System 2 — Anthropic Claude (on-demand / escalated):** Synthesizes structured narrative findings, confounders, and `suggested_next_slice` citing the computed metrics, Jev's probability breakdown, and persisted user annotations.
- **Zero-Key Fallback:** Deterministic statistical fallback when `TYPESAFE_API_KEY` and/or `ANTHROPIC_API_KEY` are unset so reviewers can run the full workflow with zero external keys.
- **Full HITL Loop (persisted in Postgres):**
  - **Confidence Gate & Constraints:** User sets Jev's confidence threshold (e.g., `≥ 0.70`), analysis lens (*Test Migration Shift*, *Audit Observer Bias*, *Compare vs. July 4th Fireworks*, or custom hypothesis), min sample size, and effort-normalized / large-birds-only constraints. Below-gate verdicts flag for System 2 escalation.
  - **Operator Feedback Loop:** Users tag/annotate insights (`Plausible`, `Observer Bias / Noise`, `Needs Follow-up` + note) and pin/exclude confounders; annotations persist in Postgres and feed back into subsequent scoped AI runs.
