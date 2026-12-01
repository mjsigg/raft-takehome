---
summary: Current architecture, pipeline rules, config and access decisions, and what is built versus not built for Veterans Day Planner & Navigator.
tags: [architecture, pipeline, go, react, postgres, jev, claude, config]
---

# Architecture & Decisions

This describes the code as it is. Earlier designs (place-discovery POC, VA News scraper, batch importer) were removed and remain in git history before `0369e75`.

## 1. Concept

- **Headliner:** find Veterans Day offers with their sources, see what is saved about each, and plan a day around them. The earlier "reliably honor" claim was dropped: the data cannot show it.
- **Why:** mission fit with RAFT, a real ingestion problem, and a natural human-in-the-loop workflow.
- **Metros** (`backend/deals/metros.go`): San Antonio, San Diego, Norfolk. Deals and planner queries are nationwide when `?metro=` is omitted.

## 2. Stack and layout

- **Compose:** `postgres` (PostgreSQL 16) and `app` (Go server plus the compiled React bundle). No separate web server.
- **Backend:** flat Go packages by ownership: `ai`, `config`, `db`, `deals`, `ingest`, `server`. Goose migrations are embedded and run at startup.
- **Frontend:** React 18, TypeScript, Vite, Leaflet, and plain CSS.
- **Routes stay in `server/routes.go`.** They are a compiled contract, so they do not belong in YAML, and one file shows the whole API.

## 3. Source pipeline

Five stages. The first four are automated in `ingest/source_pipeline.go`; the fifth is a human decision in `ingest/promote.go`.

| Stage | Procedure | Returns |
| :--- | :--- | :--- |
| VerifyURL | `fetchPage` | HTML page from a public address |
| Extract | `extractText` | cleaned text, hash, sections, links, year |
| VerifyContent | `checkRelevance` | Jev verdict (or the keyword fallback) |
| Normalize | `normalizeOffers` | offers Claude cited by block, judged by Jev, and issues |
| CompareAndPromote | `PromoteCandidate` | business, listing, and evidence rows |

- **Stages return values.** Only `checkPublicSource` changes the document and reports progress.
- **Jev before Claude:** most crawled pages have no offer, so a cheap gate runs first.
- **Unchanged pages reuse the last result** by content hash, unless sections were unread, nothing passed, or a person overrode the page check. An override covers one run.
- **Child links:** Go code, not the prompt, matches page links to offers. Each run follows the next `child_links_per_run` unchecked links, one level deep.
- **`testdata/pipeline-trace.txt`** pins events and document state for 23 ways a check can end. `UPDATE_PIPELINE_TRACE=1 go test ./ingest -run TestPipelineTrace` accepts an intended change; review the diff.

### Issues stop at their own level (`ingest/source_issues.go`)

| Level | Example | Effect |
| :--- | :--- | :--- |
| run | fetch failed, timeout, gate error | check fails |
| section | Claude call failed, section over the limit | warning; other sections continue |
| offer | cited blocks do not name the merchant, or Jev doubts it | Needs Review |
| field | date, year, ID, or location not in the cited blocks | value removed and flagged; offer survives |

**"Passed" means** the offer cites real page blocks, those blocks or the headings above them name the merchant (`ParseCitedOffer`), and Jev does not doubt the merchant or that it is a Veterans Day offer (`judgeOffers`, only with a Jev key). It does not mean the offer is complete or correctly classified.

### Run lifecycle

A run is recorded as `running` before work starts. Disconnects and restarts leave it `interrupted`, and earlier evidence is kept. Startup marks leftover runs interrupted, which **assumes one app instance**. Each page stores only its latest run; there is no run history table, by choice.

## 4. Configuration, secrets, access

- **Settings:** `config/app.yaml`, with small overlays `compose.yaml` and `gcp.yaml` selected by `APP_CONFIG_OVERLAY`. Startup rejects missing or inconsistent values.
- **Stays in Go:** domain enums, routes, and security policy (public-address and port checks).
- **Secrets:** Bitwarden Secrets Manager, injected as environment variables. `make up-ai` reads the `bws` token from Keychain.
- **`server.access`:** `local` (loopback), `local_container` (localhost URL through Docker), `password` (one shared login on every request, including reads; refuses to start without a username and a 16+ byte password; no lockout), `read_only` (no writes or AI calls). A loopback-only check rejects every request that arrives through Docker.
- **Shared login, not accounts (2026-12-01):** chosen for a short demo with a few testers. It cannot attribute changes or revoke one person. Same-origin checks stay on, and take the scheme from `X-Forwarded-Proto` behind Cloud Run.
- **Hosting (2026-12-01):** a temporary Cloud Run demo in `password` mode, one instance, Cloud SQL. Secret Manager holds only the bws token and the demo password. See [gcp-hosting.md](../ops/gcp-hosting.md).

## 5. Built versus not built

| Area | State |
| :--- | :--- |
| Source intake, child links, promotion | Built |
| Map, deals list, AI itinerary | Built; see known gaps. The Planner tab was removed 2026-12-01 |
| Local-shop scan (Geoapify, needs a key), web discovery (Claude search) | Built |
| Reliability score and grade (`deals/scoring.go`) | Code and tests exist; **no route calls it and the UI does not show it** |
| Live updates, triage, `/api/stream` | Endpoints exist; **no UI uses them** |
| Multi-year matrix or chart, KPI strip | Not built |
| `ai_judgments` table, `v_live_navigator_feed` view | Exist; unused by Go code |

## 6. Known gaps

1. **Compose loads starter data into an empty database (2026-12-01).** It replaced the unverified sample records: each quote was matched to its source page by script, with no verified badges. The server run directly still starts empty.
2. **Single-venue grounding can misattribute.** Those pages may list other merchants ("Related Discounts" on military.com), and an offer citing one of them could pass under the page's merchant. Only the Jev check stands in the way.
3. **Most saved offers have no location.** Missing coordinates are not required: chains and "participating locations" are legitimate, and trips look locations up. A scanned shop's offer gets coordinates only when its business name equals the scanned name and the website matches; the review card does not say so.
4. **Bulk promote fills gaps.** A missing category becomes `food_drink` and scope comes from the page type. It marks every deal human-verified. A missing year is no longer filled (2026-12-01): bulk skips it, and an older year needs confirmation.
5. **Override usernames are not authenticated.** The server records its configured username. The shared demo login does not change this.
6. **Extraction varies.** The same military.com text gave 200 candidates in one run and 176 in another. The answer key (`make answer-key`, 20 offers, one run) is too small to measure this.
7. **Overpass was removed (2026-12-01).** Its public servers timed out or returned 502 repeatedly. Geoapify serves trip lookups and the shop scan; without a key, trips use saved locations and the scan is off. A trial near central San Antonio returned 32 likely local shops with websites in 2s; 9 of 10 sampled sites loaded and named the shop.
8. **One offer can become two deals.** A page that states the same offer in two blocks (a title and a paragraph) yields two offers. In one sample Jev also held about 13 of 291 good-looking offers, mostly on its "supported" question.
9. **Retry cost:** re-running a page with unread sections calls Claude for every section.
10. **AI has a small role in trips.** It only chooses report highlights; with few statements its choice may match the code's.
11. **Weak at explaining the data as a whole.** There is no overview or year comparison.

## 7. Trip report (2026-12-01)

Code writes the whole report (`ai/report.go`): build steps, the offer funnel, per-stop checks, weather by year, and offer history. The model returns IDs of up to four statements for a focus the user picks. It replaced two things: the free-written briefing, which added unsupported ID advice, and a short-lived trip chat that classified questions and answered from saved fields, which did not feel useful. Weather days are cached (migration 018); history is read per stop (`deals.PastOffers`).

## 8. Direction: helping users understand the data (not built)

The data is a collection of offers that were found, so insights should be about what is saved and how well it is supported, not trends or rankings. In order: a data overview with a "check before you go" list; a 2021 against 2026 comparison per business; then questions in everyday language about all saved offers. The model turns a question into filters the user can see and correct, code computes the answer, and the model explains it with sources or says it was not recorded. City comparisons need coverage warnings. Dollar values need sourced prices.
