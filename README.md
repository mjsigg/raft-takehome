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

The app starts with **zero API keys**: the map, local-shop scan, and a keyword relevance gate work, but extracting offers needs a Claude key, and a new database has no deals yet. To enable the live AI pipeline, inject the optional keys below.

| Env Var | Optional | Enables |
| :--- | :---: | :--- |
| `TYPESAFE_API_KEY` | Yes | **System 1 Gate (TypeSafe Jev)** — fast relevance classification (`roundup` / `single_venue` / `news` / `unrelated`) before LLM extraction |
| `ANTHROPIC_API_KEY` | Yes | **System 2 Extraction (Claude Haiku 5.5)**, **Live Web Discovery (`web_search_20250305`)**, and **AI Route Planner (Claude Sonnet 5.5)** |
| `DATABASE_URL` | Auto in Compose | PostgreSQL connection string |

### Configuration and Secrets

- **Settings** live in [config/app.yaml](config/app.yaml). `APP_CONFIG_OVERLAY` names a small overlay with environment differences: [compose.yaml](config/compose.yaml) or [gcp.yaml](config/gcp.yaml).
- **Secrets** (`DATABASE_URL`, `TYPESAFE_API_KEY`, `ANTHROPIC_API_KEY`) live in Bitwarden Secrets Manager under those names and are injected at runtime by `make up-ai`, which reads the `bws-access-token` Keychain item. Without Keychain, export `BWS_ACCESS_TOKEN` and use `bws run -- 'docker compose up --build'`. Values are never stored in this repo.
- **Other environment variables:** `PORT` (set by Cloud Run), `APP_CONFIG_PATH`, and `APP_CONFIG_OVERLAY`. Compose also reads `APP_PORT` and `POSTGRES_PORT`.
- **Write access** (`server.access`): `local` accepts loopback clients, `local_container` accepts localhost URLs through Docker, and `read_only` blocks all writes and AI calls. The GCP overlay is `read_only` because the app has no login.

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
  - Every extracted offer must carry a verbatim `supporting_excerpt` grounded in the page text. An offer without one goes to Needs Review.
  - A date, year, ID, or location the excerpt does not state is removed and flagged; the offer survives.
  - Problems are saved as issues at the level they affect: run, section, offer, or field. A failed section shows as a warning and does not stop the others.
  - Closed JSON schema enums enforce `scope` (`local` | `national_franchise`), `category` (`food_drink` | `retail` | `service` | `attraction`), and normalized `eligibility` tags (`veterans`, `active_duty`, `reserve_guard`, `military_spouses`, `families_dependents`, `gold_star`).
  - Document-year detection checks the excerpt → URL path → `<title>`/`<h1>` → `publisher_modified_at` and flags stale historical pages (e.g., 2021 articles) with a warning instead of silently promoting them as 2026.
  - Unchanged re-checks short-circuit via SHA-256 `content_hash` (`$0` AI cost).
  - **Defense-in-Depth Human Override:** Reviewers can consciously bypass a System 1 (`irrelevant`) block via `Human Override: Bypass Gate & Extract →` (recorded as `gate_provider = "human_override"`). Downstream schema enforcement and verbatim grounding remain active, so an ungrounded offer can only reach Needs Review.

---

## Two-Mode Workspace

1. **Plan & Navigate:**
   - Interactive Leaflet map with metro clustering (`zoom < 10`), 20-mile click-to-search circles, and category preferences (`⚙ Preferences` modal).
   - Non-blocking top-bar background activity pill for **Discover web sources (AI)** and chunked **Scan local shops (OSM)** + **Crawl next 5 (Jev → Claude)**.
   - Grouped national brands (stored once, shown nationwide with `Find nearest in Google Maps ↗`) alongside pinned local venues (`Navigate in Google Maps ↗`, Hours, Address, Contact, Socials, and embedded `Source` links).
   - Independent `Human ✓` and `AI ✓` verification badges + Claude AI timed itinerary generator.
2. **Find & Add Deals:**
   - Full-viewport 2-pane TUI with live SSE stage streaming, elapsed timers, model selector (`⚙`), left-pane status filters (`All` / `OK` / `Warn` / `Errors`), and right-pane artifact inspector.
   - **CompareAndPromote** partitions candidates into **New Ready** (with `Select all` + `Verify & Promote All`; currently fills a missing year, category, or scope with a default), **Needs Review** (yellow manual fix-and-promote with Parse-Don't-Validate re-checking), and **Skipped · In DB** (automatic Postgres deduplication).

---

## API Surface

All routes are centralized in [backend/server/routes.go](backend/server/routes.go):

| Method & Path | Purpose |
| :--- | :--- |
| `GET /api/health` | Service health, active providers, configured timezone |
| `GET /api/metros` | Supported metros metadata |
| `GET /api/deals` | Registered deals with `ai_verified`, `human_verified`, `phone`, `website_url`, `socials`, and `evidence_url` |
| `GET /api/planner` | Multi-year participation summary for businesses with a location |
| `POST /api/ai/itinerary` | Synthesize timed Veterans Day route + Google Maps directions URL |
| `GET /api/source-documents` | List registered source checks with `already_in_db` candidate flags |
| `POST /api/source-documents` | Run the 5-stage pipeline (supports `Accept: text/event-stream` for live SSE + depth-1 hops) |
| `POST /api/source-documents/{id}/promote` | Promote a verified/edited candidate into canonical `businesses`, `deal_listings`, and `source_evidence` |
| `POST /api/sources/discover` | Live open-web source discovery for a map coordinate via Anthropic `web_search` |
| `POST /api/sources/scan-area` | Indexed OSM Overpass bounding-box scan for local businesses with websites/socials |

---

## Local Development & Tests

Run `make` to list targets. The common ones:

| Command | Does |
| :--- | :--- |
| `make up` | Full Docker Compose stack without AI keys |
| `make up-ai` | Same, with keys injected from Bitwarden |
| `make run` / `make run-ai` | Server on the host with Postgres in Docker; output also goes to `backend/logs/server.log` |
| `make test` | Backend vet and tests, frontend typecheck |

Ports default to 8080 (app) and 5433 (Postgres), for example `make up APP_PORT=8090`. Set `RAFT_SOURCE_TEST_DATABASE_URL` to a disposable PostgreSQL database to also run the database tests.

## Status and Known Limits

- Promoted deals have no map location yet, so they appear in the deals list but not as pins, and not in the planner.
- Grounding rejects some valid offers, for example when the excerpt omits the merchant's name.
- Reliability scoring, triage, and live-update endpoints exist but have no UI.
- The app has no login, so the GCP overlay is read-only.

See [decisions.md](playbook/architecture/decisions.md) for the full list and the reasoning.
