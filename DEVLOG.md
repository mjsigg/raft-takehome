# Devlog — raft-takehome

## 2026-11-26 — Project Kickoff & Full Architecture Lock-In (`/grill-me`)

### Context
- Initialized `~/workspace/raft-takehome` with a project-local `playbook/` and this `DEVLOG.md`.
- Captured the full RAFT Full Stack Tech Challenge brief in `playbook/challenge/brief.md`.
- Completed `/grill-me` design interview and locked in the full architecture in `playbook/architecture/decisions.md`.

### Locked-In Decisions
- **Concept & Headliner:** Urban Bird Migration × Cultural Events Analyzer — *"How do dense urban events reshape bird migration — and how do we tell real ecological shifts apart from human observer bias?"* (5 North American Chinatowns across flyways: SF, NYC, Chicago, Houston, LA × Lunar New Year, Mid-Autumn Festival, and July 4th fireworks control).
- **Topology:** 2-container Docker Compose (`postgres` + `app` Go server serving both `/api/*` + `/api/stream` SSE and compiled React `dist/` on `:8080`, avoiding an unnecessary Nginx proxy layer).
- **Repo & Config Convention:** Flat `backend/` (`main.go`, `models/`, `config/`, `db/`, `ingest/`, `analytics/`, `ai/`, `api/`), `frontend/`, root `config/*.yaml` (`sites.yaml`, `events.yaml`, `guilds.yaml` — K8s `ConfigMap`-style), `.env.example` (secrets/runtime overrides), and `data/` (bundled seed data).
- **Data Strategy:** Hybrid ETL → immutable base tables (`observations`, `sites`, `cultural_events`) → PostgreSQL projection views (`v_daily_site_metrics`, `v_event_aligned_observations`), pre-seeded 2019–2025 GBIF/iNaturalist data + live iNaturalist SSE stream.
- **Stack:** Go 1.22 (`net/http` + `pgx/v5`) + TypeScript/React (Vite + Tailwind + Leaflet + Recharts) + PostgreSQL 16 + Docker Compose.
- **Analytics:** Day-0 event alignment, event-vs-baseline lift & z-score, YoY consistency, observer-effort normalization toggle, Large Birds taxonomic grouping, and median distance-from-center (`Δ km`) shift.
- **UI:** Executive KPI Strip + 3 linked views (Interactive Map with concentric/displacement rings + Day-0 Event-Overlay Timeline with Raw/Effort-Normalized & July 4th control toggles + Species/Guild Lift Table & Live SSE Feed).
- **AI + HITL:** System 1 **TypeSafe Jev** (`jev-latest` for fast, parallel, calibrated typed verdicts/confidence) + System 2 **Anthropic Claude** (on-demand/escalated narrative synthesis) + deterministic statistical fallback when keys are unset; full HITL loop with user confidence gate, lens/constraints/hypothesis, and persisted operator annotations/confounder exclusions in Postgres.
- **Ops & Cadence:** Local Docker Compose + GitHub Actions CI + thorough `README.md`; optional GCP Cloud Run deploy after local v1 is solid. Building collaboratively step-by-step.

### Next Steps
1. Initialize git repo, commit playbook + devlog + `.gitignore`, and push to private GitHub repo (`raft-takehome`).
2. Build base config layer (`config/{sites,events,guilds}.yaml`, `.env.example`, `backend/go.mod`, `backend/config/config.go` + tests) and review together.
3. Probe real 2019–2025 GBIF/iNaturalist bird observations for SF Chinatown, verify data density, and build seed fetcher (`data/seed_observations.jsonl.gz`).
4. Build PostgreSQL schema/migrations + projection views + Go backend (`models`, `db`, `ingest`, `analytics`, `ai`, `api` + SSE).
5. Build React/TS frontend (KPI strip + 3 linked views + AI HITL panel).
6. Verify full `docker compose up --build` end-to-end + write `README.md` with architecture & tradeoffs + grant GitHub read access to RAFT reviewers.
