# Devlog — raft-takehome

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
