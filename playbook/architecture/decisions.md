---
summary: Locked-in architecture, domain premise, multi-source ETL contract, reliability grading, UI views, System 1 (Jev) + System 2 (Claude) HITL loop, and delivery plan for Veterans Day Planner & Navigator.
tags: [architecture, stack, veterans-day, go, react, postgres, jev, claude, sse]
---

# Architecture & Stack Decisions (Locked In)

## 1. Concept, Headliner & Story
- **Project:** **Veterans Day Planner & Navigator**
- **Headliner:** *"Know which businesses reliably honor Veterans Day — and navigate live day-of deals, wait times, and newly discovered offers with AI-assisted verification."*
- **Why this target:** Strong mission resonance with RAFT (defense/military community), a clear two-mode operational workflow (**Planner** for multi-year reliability + **Live Navigator** for day-of execution), and a natural, real-world use case for contract-conforming ingestion agents, calibrated System 1 grading (Jev), System 2 route/conflict synthesis (Claude), and Human-in-the-Loop triage.
- **Target Metro Areas (configurable in `config/metros.yaml`):**
  1. **San Antonio, TX** ("Military City USA")
  2. **San Diego, CA**
  3. **Norfolk, VA**

## 2. Tech Stack & Topology
- **2-Container Topology (Docker Compose):**
  1. **`postgres`** (PostgreSQL 16 with healthcheck, persistent volume, and startup SQL migrations).
  2. **`app`** (Go 1.22 server serving both `/api/*` + `/api/stream` SSE and the compiled React static bundle on `:8080` — avoiding an unnecessary Nginx proxy layer while keeping deployment simple and Cloud Run–ready).
- **Repo & Config Convention (K8s `ConfigMap` + `Secret`-ready):**
  - Flat `backend/` (`go.mod`, `main.go`, `models/`, `config/`, `db/`, `ingest/`, `analytics/`, `ai/`, `api/`).
  - `frontend/` (TypeScript + React 18 + Vite + Tailwind CSS + `TanStack Query` + **Leaflet** + **Recharts** + native `EventSource` SSE).
  - Root `config/*.yaml` (`metros.yaml`, `sources.yaml`, `grading.yaml` — non-secret domain config, K8s `ConfigMap`-style).
  - Root `.env.example` (runtime settings & optional API keys — K8s `Secret`-style).
  - Root `data/` (bundled reproducible historical seed file).
- **Coding Style:** Follows `~/workspace/first-mate/playbook/coding/preferences.md` (parse don't validate, explicit returns & errors as values, Carmack-style linear co-located functions, procedural top-down entry points & type-named constructors).
- **Working Cadence:** Collaborative step-by-step build — walk through each decision, contract, and layer together rather than bulk-generating unattended.

## 3. Data Ingestion (Multi-Source ETL → Base Tables → Projections)
- **Sources (multi-type):**
  - **National Franchises** (historical 2021–2025 Veterans Day offers across restaurant, coffee, retail, and service chains).
  - **Local Businesses** (independent veteran-friendly spots in each metro).
  - **Social Media & Community Corroborations** (Reddit/community/news posts verifying or flagging live changes).
  - **Atypical / Unstructured Sources (Day-Of Agent Intake):** Messy flyers, local posts, or live user tips conformed by an ingestion agent into our strict `DealOffer` contract (`business`, `category`, `offer_summary`, `id_required`, `hours`, `location`, `source_type`, `evidence_url`).
- **Base Tables (Immutable Source of Truth):**
  - `businesses` (canonical venue identity, metro, category, lat/lon, franchise vs. local).
  - `deal_sightings` (year-by-year historical & current-year offer records per business, idempotently upserted).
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
