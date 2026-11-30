---
summary: Locked-in architecture, domain premise, multi-source ETL contract, reliability grading, UI views, System 1 (Jev) + System 2 (Claude) HITL loop, and delivery plan for Veterans Day Planner & Navigator.
tags: [architecture, stack, veterans-day, go, react, postgres, jev, claude, sse]
---

# Architecture & Stack Decisions (Locked In)

## 1. Concept, Headliner & Story
- **Project:** **Veterans Day Planner & Navigator**
- **Headliner:** *"Know which businesses reliably honor Veterans Day — and navigate live day-of deals, wait times, and newly discovered offers with AI-assisted verification."*
- **Why this target:** Strong mission resonance with RAFT (defense/military community), a clear two-mode operational workflow (**Planner** for multi-year reliability + **Live Navigator** for day-of execution), and a natural, real-world use case for contract-conforming ingestion agents, calibrated System 1 grading (Jev), System 2 route/conflict synthesis (Claude), and Human-in-the-Loop triage.
- **Target Metro Areas (domain catalog in `backend/deals/metros.go`):**
  1. **San Antonio, TX** (`san-antonio`, "Military City USA")
  2. **San Diego, CA** (`san-diego`)
  3. **Norfolk, VA** (`norfolk`)
  *(API queries `GET /api/deals` and `GET /api/planner` default to **nationwide** across all metros when `?metro=` is omitted.)*

## 2. Tech Stack & Topology
- **2-Container Topology (Docker Compose):**
  1. **`postgres`** (PostgreSQL 16 with healthcheck, persistent volume, and startup SQL migrations).
  2. **`app`** (Go 1.22 server serving both `/api/*` + `/api/stream` SSE and the compiled React static bundle on `:8080` — avoiding an unnecessary Nginx proxy layer while keeping deployment simple and Cloud Run–ready).
- **Repo & Config Convention (K8s `ConfigMap` + `Secret`-ready, Go-idiomatic layout):**
  - Flat `backend/` grouped by capability (no MVC `controllers/`/`services/`/`models/` layers): `go.mod`, `main.go`, `config/`, `db/` (`pgxpool` + `//go:embed` `goose/v3` SQL migrations), `deals/` (parsed domain types + explicit `pgx` SQL + reliability scoring), `ingest/`, `ai/`, `server/` (HTTP + SSE + static React bundle).
  - `frontend/` (TypeScript + React 18 + Vite + Tailwind CSS + `TanStack Query` + **Leaflet** + **Recharts** + native `EventSource` SSE).
  - Root `config/app.yaml` (single Helm `values.yaml` / K8s `ConfigMap`-style runtime config for `server`, `database`, `ai`, `app` knobs — no domain data or secrets).
  - Root `.env.example` (runtime secrets & env overrides — K8s `Secret`-style, loaded into `cfg.Secrets` with `json:"-"`).
  - Root `data/` (bundled reproducible historical seed file).
- **Coding Style:** Follows `~/workspace/first-mate/playbook/coding/preferences.md` (parse don't validate, explicit returns & errors as values, Carmack-style linear co-located functions, procedural top-down & type-named constructors, composition over inheritance).
- **Working Cadence:** Collaborative step-by-step build — walk through each decision, contract, and layer together rather than bulk-generating unattended.

## 3. Data Ingestion (Multi-Source ETL → Base Tables → Projections)
- **Sources (multi-type):**
  - **National Franchises** (historical 2021–2025 Veterans Day offers across restaurant, coffee, retail, and service chains).
  - **Local Businesses** (independent veteran-friendly spots in each metro).
  - **Social Media & Community Corroborations** (Reddit/community/news posts verifying or flagging live changes).
  - **Atypical / Unstructured Sources (Day-Of Agent Intake):** Messy flyers, local posts, or live user tips conformed by an ingestion agent into our strict `DealOffer` contract (`business`, `category`, `offer_summary`, `id_required`, `hours`, `location`, `source_type`, `evidence_url`).
- **Base Tables (Immutable Source of Truth, managed via incremental `goose` migrations):**
  - `businesses` (canonical merchant identity with semantic `TEXT` PK e.g. `'starbucks'`, `scope`, `category`, `website_url`).
  - `locations` (physical venues/map pins with `UUID` PK, `business_id`, `metro`, `address`, `city`, `state`, `lat`, `lon`, `phone`, unique on `(business_id, metro, address)`).
  - `deal_listings` (year-by-year historical & current-year offer records per `business_id` + optional `location_id` override, `time_window`, `fulfillment`, `id_required`, idempotently upserted).
  - `source_evidence` (corroborating links/posts/tips with raw payload JSONB for auditability).
  - `live_updates` (real-time day-of operational status: open, wait time, sold out, deal modified, newly discovered).
  - `ai_judgments` & `triage_decisions` (System 1 Jev scores, System 2 Claude summaries, and human HITL approvals/edits/flags).
- **Projections (PostgreSQL Views):**
  - `v_business_reliability` (multi-year streak count, active years, source diversity, corroboration count, reliability score, grade).
  - `v_live_navigator_feed` (current-day active offers merged with latest wait/status updates and human triage state).
- **Live Stream (SSE Bonus):** `/api/stream` pushes newly conformed day-of offers, live wait/status updates, and human triage approvals to connected React clients in real time.

## 4. Non-Trivial Analytics & Reliability Grading (Go + PostgreSQL)
- **4-Tier Reliability Grade (backed by a `0–100` Reliability Score):**
  - **`Confirmed`** — Verified active for the current year from an authoritative or human-approved source.
  - **`Likely`** — Consistent participation for `≥ 3` of the past `N` years (e.g., 3+ consecutive/recent years).
  - **`Possible`** — Intermittent participation (`1–2` years) or single uncorroborated mention.
  - **`Unsure`** — Conflicting reports, low corroboration, or atypical unverified tip awaiting triage.
- **Reliability Score (`0–100`):** Weighted combination of multi-year streak consistency, recency, source diversity (franchise/official + local news + social corroboration), and negative penalties for conflicting/expired flags.
- **Route & Category Analytics:** Aggregates offer coverage by meal/time-slot (Breakfast, Coffee, Lunch, Retail/Services, Dinner), ID requirement breakdown (`Military ID`, `VA Card`, `DD-214`, `Any Proof`), and proximity clustering for route planning.

## 5. UI Representations (KPI Strip + 3 Linked Views)
0. **Executive KPI Strip:** Total Tracked Businesses, `Confirmed` / `Likely` Counts, Active Live Updates Today, Pending HITL Triage Queue Count.
1. **Interactive Navigator Map (Leaflet + Google Maps Handoff):**
   - Zero-key OpenStreetMap/Leaflet map with business pins colored by reliability grade (`Confirmed` / `Likely` / `Possible` / `Unsure`), pulsing markers for live SSE discoveries/updates, and selected route polyline.
   - One-click **"Navigate in Google Maps"** deep-link (`https://www.google.com/maps/dir/?api=1&...`) for any individual stop or multi-stop itinerary.
2. **Planner Reliability Matrix & Analytics (Recharts + Drill-Down Table):**
   - Multi-year consistency chart (`2021–2025` participation streaks & category distribution) + searchable/filterable table showing year-by-year checkmarks, reliability score (`0–100`), ID requirements, and corroboration count.
   - Clicking a business/category cross-filters the map and scopes the AI/Triage panel.
3. **Live Navigator Feed & Agent HITL Triage Panel (SSE):**
   - Real-time stream of day-of status changes and atypical-source discoveries conformed into our `DealOffer` contract.
   - Displays **Jev (System 1)** calibrated probability/confidence bars, confidence-gate badge, and one-click human triage controls (`Approve`, `Flag Wait / Sold Out`, `Edit Contract`, `Reject`).

## 6. AI Insight Layer (Contract Agent + System 1 Jev + System 2 Claude) & HITL
- **Atypical-Source Contract-Conformance Agent:** Parses unstructured text/posts/tips into a strictly validated `models.DealOffer` contract (never lets unparsed prose enter the DB or live feed).
- **System 1 — TypeSafe Jev (`jev-latest`, `POST https://api.typesafe.ai/v1/systemone`):** Fast, parallel, typed judgments on structured business/offer snapshots:
  - `reliability_grade` (`choice`: `confirmed | likely | possible | unsure`) → calibrated probabilities + confidence.
  - `is_legitimate_offer` (`noul`: `0–1`).
  - `corroboration_strength` (`score`: `1–5`).
- **System 2 — Anthropic Claude (on-demand / escalated):**
  - Reconciles conflicting corroborations on below-gate items.
  - Generates/adjusts a practical **Veterans Day Itinerary** for the user's selected metro, preferences, and live wait-time constraints.
- **Zero-Key Fallback:** Deterministic rule/scoring fallback when `TYPESAFE_API_KEY` and/or `ANTHROPIC_API_KEY` are unset so reviewers can test the full workflow via `docker compose up --build` with zero keys.
- **Full HITL Loop (persisted in Postgres):**
  - User controls the **Jev confidence gate** (e.g., `≥ 0.75`), filter constraints (e.g., `Confirmed/Likely only`, `No DD-214 required`, `Local businesses only`), and triages below-gate/atypical offers (`Approve` / `Edit` / `Flag` / `Reject`).
  - Every human decision persists in Postgres, immediately updates the live SSE Navigator feed, and feeds into subsequent AI route/reconciliation runs.

## 7. First-Pass Map POC (Database-Free)

A React 18 and TypeScript page opens a Leaflet map around San Antonio. Click a point or select **Use map center** to preview a 20-mile circle. **Search this area** submits the request for places and, independently, the request for tracked deals. The sidebar category filter applies to the returned places and their pins in memory. A dashed circle marks an unsubmitted preview. The sidebar identifies any source still showing results from a previous area. Named restaurants, cafés, fast food, supermarkets, hairdressers, and museums are candidate places from OpenStreetMap. The browser calls the same-origin `GET /api/places/nearby?lat=…&lon=…` because discovery has no offer or verification data. Leaflet loads the basemap tiles, and the map attributes OpenStreetMap contributors. [OpenStreetMap tile usage policy](https://operations.osmfoundation.org/policies/tiles/)

Pin popups show the address, phone, website, and opening hours when tagged on the returned OpenStreetMap record. **Not listed** means the record has no usable value for that field. Details come from the same Overpass response, so opening a pin makes no additional provider request. [OpenStreetMap contact tags](https://wiki.openstreetmap.org/wiki/Key:contact:*)

The `backend/cmd/map-poc` entry point serves the Vite bundle and the places API in one Go process. This entry point binds to loopback by default and needs no app YAML, database, API keys, or containers. The DB-backed app keeps its existing startup and routes. The browser retains its last successful result in memory during refreshes and failures. This pass covers discovery only. Offers, AI, routing, and event selection are outside this slice.

From the repository root, install frontend dependencies, build, and start the Go process.

```sh
npm --prefix frontend ci
npm --prefix frontend run build
(cd backend && go run ./cmd/map-poc)
```

Open [the local map](http://127.0.0.1:8080). Pass `-addr 127.0.0.1:8081` after `./cmd/map-poc` if port 8080 is in use. Set `OVERPASS_URL` to override the default `https://ovp.dresel.systems/api-na/interpreter` if the public instance is unavailable. The query requests an 8-second execution budget and Go gives the entire upstream request 10 seconds. HTTP errors, malformed responses, and JSON runtime remarks produce a refresh failure.

The backend queries the bounding box of the 32,186.88-meter circle, then checks each returned pin's distance before rendering it. A direct 20-mile Overpass `around` query timed out at the configured instance. The bounding-box query returned 194 in-circle pins across all six categories in 3.58 seconds on the local San Antonio smoke test. The query reads up to 201 candidates to detect truncation and returns at most 200 pins. Capping happens before the exact circle filter, so a capped result may contain fewer than 200 pins. The cap limits output volume, and ordering follows Overpass's spatial index. Node coordinates and way or relation bounding-box centers are keyed by OSM type and ID. [Overpass QL query and output reference](https://wiki.openstreetmap.org/wiki/Overpass_API/Overpass_QL)

The map server writes one structured completion record per discovery or tracked-deal request to its process logs. Hovering, panning, and preview clicks produce no nearby-search record. Check `outcome`, `elapsed_ms`, and `http_status` first. For discovery, `upstream_status` records the provider's HTTP response when headers arrived. `upstream_rate_limited` means Overpass sent HTTP 429. `upstream_query_timeout` identifies a timeout in an Overpass runtime remark, while `overpass_client_timeout` identifies a deadline on the Go request to Overpass. A successful `empty` discovery reports zero returned pins, along with the raw candidate count and cap flags. The separate tracked-deal record distinguishes no saved offers from a disabled or failing database. The map uses the available width with the area controls and filters above it. The sidebar switches between Results and Search activity and stacks below the map on narrow screens. Search activity reads the latest submitted search’s per-source outcomes from UI state. Loading and failures stay visible next to the search controls. Discovery error responses expose only a safe code for timeout, rate limiting, or general failure. Search coordinates and raw provider remarks are omitted.

## 8. First Deal Source (VA News, Veterans Day 2026)

The ingestion command derives its WordPress search from Veterans Day 2026 and selects a single VA News roundup by year, event, and offer topic. It fetches the selected post by WordPress ID and extracts the San Antonio Zoo offer as a typed, unverified listing draft with its exact supporting text, publisher, and canonical URL. The public search and post routes require no key. [WordPress search reference](https://developer.wordpress.org/rest-api/reference/search-results/) · [VA News roundup](https://news.va.gov/150505/2026-veterans-day-discounts-free-meals-offers/)

From the repository root:

```sh
(cd backend && go run ./cmd/ingest-va-news)
(cd backend && go run ./cmd/ingest-va-news -inspect Starbucks)
```

The first command uses a deterministic extractor for the Zoo's November admission offer. The second looks up the source text for a named business without producing a listing draft. If the roundup is absent or ambiguous, or if the Zoo wording changes beyond what the parser supports, the command fails with an explicit error. Use `-inspect 'San Antonio Zoo'` to review changed wording. The live entry says ID is required and leaves the type of proof unspecified. The draft records `requires_id: true` with `id_required: none_stated` for the proof type.

JSON output is a review handoff for the existing deal listing and source evidence model. Hours and redemption details stay unknown when the article omits them. The default command only prints the draft and needs neither Postgres nor Claude. The map can still run independently in discovery-only mode.

### Persist and show the San Antonio Zoo draft

Point `DATABASE_URL` at a project Postgres database. If port 5432 is free, the existing `docker compose up -d postgres` service uses `postgres://raft:raft@127.0.0.1:5432/raft?sslmode=disable`. From the repository root, run:

```sh
(cd backend && go run ./cmd/ingest-va-news -persist)
npm --prefix frontend run build
(cd backend && MAP_DATABASE_URL="$DATABASE_URL" go run ./cmd/map-poc)
```

The opt-in import runs migrations and inserts the location-specific listing and VA News evidence in one transaction. The listing remains unverified, with unknown service hours and redemption method. Evidence preserves the exact excerpt, the WordPress ID, the reported month, and the distinction between ID being required and the type being unspecified. Re-importing reuses the existing IDs and preserves subsequent listing edits and review status. The venue point is the center of the Zoo's OpenStreetMap feature. [VA News evidence](https://news.va.gov/150505/2026-veterans-day-discounts-free-meals-offers/) · [OpenStreetMap Zoo feature](https://www.openstreetmap.org/way/78490961)

Submit a 20-mile area to request OpenStreetMap discovery and saved Veterans Day 2026 offers in parallel. Each source can return results or fail independently. The map and sidebar show both sources together and prefer the saved offer for an exact OpenStreetMap feature match. **Tracked deals only** hides discovery results without fetching again. The category filter applies to discovered places. The app keeps the last successful results per source and labels results from a previous area. Starting without `MAP_DATABASE_URL` keeps discovery usable and reports that tracked deals are unavailable.


### San Antonio 2026 batch import

Run `(cd backend && go run ./cmd/ingest-va-news -batch)` for a dry run. With `DATABASE_URL` set to the project database, add `-persist` to write the resolved drafts and evidence in one transaction. The default Zoo-only command and standalone VA News `-inspect` remain available.

The batch starts with VA News for the Zoo and reads the Alamo and Six Flags Fiesta Texas event pages for their venue-specific offers. Deterministic parsers populate observed merchant wording, offer and eligibility, dates and hours where stated, explicit venue scope, proof requirements, and source evidence. The venue transform normalizes case, punctuation, and spacing, then checks known aliases and the separately stated venue scope. Unresolved, ambiguous, or changed source entries are reported as skips. A participating-location claim such as the VA News Starbucks entry does not identify a San Antonio branch.

The batch maps the Alamo Exhibit to the Ralston Family Collections Center and uses the Fiesta Texas park feature. Venue coordinates are pinned to exact OpenStreetMap IDs. Saved offers retain the actual publisher and source text, and retries preserve the original listing and evidence IDs as well as reviewer edits. The map retrieves all sourced San Antonio drafts for the selected 20-mile radius and displays exact event dates when the source supplies them. [Alamo event](https://www.thealamo.org/veterans-day) · [Fiesta Texas event](https://www.sixflags.com/fiestatexas/events/veterans-day-military-appreciation)

## 9. Public Source URL Intake

On the local map, open **Sources**, enter a public page URL, and select **Check page**. The registry stores the original and normalized canonical URLs, publisher host, first seen, last checked, last successful extraction, and the publisher's declared modification time when present. A repeat check reuses the document identity. Failed or unsupported checks and checks without credentials leave the previous successful extraction timestamp and evidence available for review.

With `ANTHROPIC_API_KEY` configured, every eligible HTML page uses the same Claude JSON schema. `ANTHROPIC_EXTRACTION_MODEL` optionally overrides the default Claude Sonnet 4.6. The input is bounded, cleaned page text, and the server validates the JSON shape, exact supporting excerpt, and sourced fields before attaching the publisher and URL to an unverified candidate. Ambiguous or unstated venue scope stays as observed text or null. The form distinguishes fetch failure, unsupported content, extraction unavailable, extraction failure, completed extraction with no candidates, and candidates produced. There are no automatic listing writes. [Claude structured outputs](https://platform.claude.com/docs/en/build-with-claude/structured-outputs)

Intake uses a bounded public-only HTTP client with redirect and IP checks. The local map applies the registry migration when started with `MAP_DATABASE_URL`. Without a Claude key, public HTML can still be fetched and registered, with extraction unavailable. The curated batch importer is a separate command. These [example URLs](../../data/source-intake-examples.json) are inputs for manual checks. See a synthetic [model JSON example](../../backend/ingest/testdata/source-model-example.json) and [mapped candidate JSON](../../backend/ingest/testdata/source-mapped-example.json).
