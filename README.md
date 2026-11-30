# Veterans Day Planner & Navigator

A full-stack **Go + PostgreSQL + React/Leaflet** application for discovering, verifying, and navigating Veterans Day deals — combining a two-channel discovery engine with a live **System 1 (TypeSafe Jev) → System 2 (Anthropic Claude 5.5) → Human-in-the-Loop** verification pipeline.

---

## Quick Start (Docker Compose)

Run the entire stack (PostgreSQL 16 + embedded Goose migrations + Go API + compiled React SPA) with one command:

```bash
docker compose up --build
```

Open **http://localhost:8080** (override host ports with `APP_PORT=8081 POSTGRES_PORT=5433 docker compose up --build` if `8080` or `5432` are already in use).

### Zero-Key Fallback vs. Live AI Keys

The app runs out of the box with **zero API keys** (deterministic triage fallback, local OSM area scanning, multi-year Postgres storage, map & planner). To enable the live AI pipeline, set optional environment variables (via `.env`, shell export, or `bws run`):

| Env Var | Optional | Enables |
| :--- | :---: | :--- |
| `TYPESAFE_API_KEY` | Yes | **System 1 Gate (TypeSafe Jev)** — fast relevance classification (`roundup` / `single_venue` / `news` / `unrelated`) before LLM extraction |
| `ANTHROPIC_API_KEY` | Yes | **System 2 Extraction (Claude Haiku 5.5)**, **Live Web Discovery (`web_search_20250305`)**, and **AI Route Planner (Claude Sonnet 5.5)** |
| `DATABASE_URL` | Auto in Compose | PostgreSQL connection string |

---

## Architecture

### Two-Channel Discovery → Unified 5-Stage Pipeline

```text
Track 1: Area Directory Sweep (long-tail small businesses the algo misses)
  Map area + preferred categories ──► OSM Overpass (websites, phones, hours, socials) ──┐
                                                                                        ├──► 5-Stage Pipeline
Track 2: Direct Source Intake (chains, roundups, local news)                            │    1. VerifyURL (SSRF & HTTP policy)
  Live AI Web Search / URL / Manual ────────────────────────────────────────────────────┘    2. Extract (comment-stripped + SHA-256 cache)
                                                                                             3. VerifyContent (Jev — System 1 gate)
                                                                                             4. Normalize (Claude 5.5 — header-chunked JSON)
                                                                                             5. CompareAndPromote (Human sign-off)
                                                                                                       │
                                                                                                       ▼
                                                                                        PostgreSQL Deals & Navigator
                                                                                        (ai_verified + human_verified + source link)
```

- **Why a System 1 Gate (Jev) before System 2 (Claude)?**
  Neighborhood businesses rarely appear in national roundups. Sweeping local business directories (OSM Overpass today; Google Places / Meta Graph API connectors in production) means ~90–95% of crawled homepages have no Veterans Day offer. **Jev** filters them out in ~200ms so **Claude** only runs on relevant pages.
- **Editorial-Only, Header-Aware Chunking:**
  HTML extraction strips non-editorial noise (WordPress comment threads, sidebars, forms) and segments large roundups along `h1`/`h2`/`h3` boundaries into parallel `2.6 KB` chunks — preventing `max_tokens` truncation and preserving section context.
- **Anti-Hallucination & Freshness Guardrails:**
  - Every extracted offer must carry a verbatim `supporting_excerpt` grounded in the page text.
  - Closed JSON schema enums enforce `scope` (`local` | `national_franchise`), `category` (`food_drink` | `retail` | `service` | `attraction`), and normalized `eligibility` tags (`veterans`, `active_duty`, `reserve_guard`, `military_spouses`, `families_dependents`, `gold_star`).
  - Document-year detection checks the excerpt → URL path → `<title>`/`<h1>` → `publisher_modified_at` and flags stale historical pages (e.g., 2021 articles) with a warning instead of silently promoting them as 2026.
  - Unchanged re-checks short-circuit via SHA-256 `content_hash` (`$0` AI cost).
  - **Defense-in-Depth Human Override:** Reviewers can consciously bypass a System 1 (`irrelevant`) block via `Human Override: Bypass Gate & Extract →` (recorded audibly as `gate_provider = "human_override"`). Downstream schema enforcement and verbatim grounding remain active, so even an accidental override on an off-topic page still yields `0` ungrounded deals.

---

## Two-Mode Workspace

1. **Plan & Navigate:**
   - Interactive Leaflet map with metro clustering (`zoom < 10`), 20-mile click-to-search circles, and category preferences (`⚙ Preferences` modal).
   - Non-blocking top-bar background activity pill for **Discover web sources (AI)** and chunked **Scan local shops (OSM)** + **Crawl next 5 (Jev → Claude)**.
   - Grouped national brands (stored once, shown nationwide with `Find nearest in Google Maps ↗`) alongside pinned local venues (`Navigate in Google Maps ↗`, Hours, Address, Contact, Socials, and embedded `Source` links).
   - Independent `Human ✓` and `AI ✓` verification badges + Claude AI timed itinerary generator.
2. **Find & Add Deals:**
   - Full-viewport 2-pane TUI with live SSE stage streaming, elapsed timers, model selector (`⚙`), left-pane status filters (`All` / `OK` / `Warn` / `Errors`), and right-pane artifact inspector.
   - **CompareAndPromote** partitions candidates into **New Ready** (with `Select all` + `Verify & Promote All`), **Needs Review** (yellow manual fix-and-promote with Parse-Don't-Validate re-checking), and **Skipped · In DB** (automatic Postgres deduplication).

---

## API Surface

All routes are centralized in [backend/server/routes.go](backend/server/routes.go):

| Method & Path | Purpose |
| :--- | :--- |
| `GET /api/health` | Service health, active providers, configured timezone |
| `GET /api/metros` | Supported metros metadata |
| `GET /api/deals` | Registered deals with `ai_verified`, `human_verified`, `phone`, `website_url`, `socials`, and `evidence_url` |
| `GET /api/planner` | Multi-year business participation summary |
| `POST /api/ai/itinerary` | Synthesize timed Veterans Day route + Google Maps directions URL |
| `GET /api/source-documents` | List registered source checks with `already_in_db` candidate flags |
| `POST /api/source-documents` | Run the 5-stage pipeline (supports `Accept: text/event-stream` for live SSE + depth-1 hops) |
| `POST /api/source-documents/{id}/promote` | Promote a verified/edited candidate into canonical `businesses`, `deal_listings`, and `source_evidence` |
| `POST /api/sources/discover` | Live open-web source discovery for a map coordinate via Anthropic `web_search` |
| `POST /api/sources/scan-area` | Indexed OSM Overpass bounding-box scan for local businesses with websites/socials |

---

## Local Development & Tests

```bash
# Start Postgres (adjust POSTGRES_PORT if 5432 is in use)
POSTGRES_PORT=5433 docker compose up -d postgres

# Backend tests
cd backend
go vet ./...
go test ./...

# Frontend typecheck & build
cd ../frontend
npm ci
npm run build

# Run unified backend serving frontend/dist
cd ../backend
PORT=8081 DATABASE_URL="postgres://raft:raft@127.0.0.1:5433/raft?sslmode=disable" go run .
```

Non-secret runtime configuration lives in [config/app.yaml](config/app.yaml) (`server`, `database`, `ai`, `app`); secrets are injected strictly via environment variables.
