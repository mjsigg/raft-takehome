---
summary: Current architecture, pipeline rules, config and access decisions, and what is built versus not built for Veterans Day Planner & Navigator.
tags: [architecture, pipeline, go, react, postgres, jev, claude, config]
---

# Architecture & Decisions

This describes the code as it is. Earlier designs (place-discovery POC, VA News scraper, batch importer) were removed and remain in git history before `0369e75`.

## 1. Concept

- **Headliner:** *"Know which businesses reliably honor Veterans Day, and navigate day-of deals with AI-assisted verification."*
- **Why:** mission fit with RAFT, a real ingestion problem, and a natural human-in-the-loop workflow.
- **Metros** (`backend/deals/metros.go`): San Antonio, San Diego, Norfolk. Deals and planner queries are nationwide when `?metro=` is omitted.

## 2. Stack and layout

- **Compose:** `postgres` (PostgreSQL 16) and `app` (Go server plus the compiled React bundle). No separate web server.
- **Backend:** flat Go packages by ownership: `ai`, `config`, `db`, `deals`, `ingest`, `server`. Goose migrations are embedded and run at startup.
- **Frontend:** React 18, TypeScript, Vite, Leaflet, and plain CSS.
- **Routes stay in `server/routes.go`.** They are a compiled contract, so they do not belong in YAML, and one file shows the whole API.
- **Style:** `~/workspace/first-mate/playbook/coding/preferences.md` and `go-conventions.md`.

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
- **`server.access`:** `local` (loopback), `local_container` (localhost URL through Docker), `read_only` (no writes or AI calls). A loopback-only check rejects every request that arrives through Docker.
- **GCP is the target host, not deployed.** The overlay is read-only because the app has no login. Open: how Cloud Run reaches bws (proposed: keep only the bws token in Google Secret Manager).

## 5. Built versus not built

| Area | State |
| :--- | :--- |
| Source intake, child links, promotion | Built |
| Map, deals list, planner list, AI itinerary | Built; see known gaps |
| Local-shop scan (Overpass), web discovery (Claude search) | Built |
| Reliability score and grade (`deals/scoring.go`) | Code and tests exist; **no route calls it and the UI does not show it** |
| Live updates, triage, `/api/stream` | Endpoints exist; **no UI uses them** |
| Multi-year matrix or chart, KPI strip | Not built |
| `ai_judgments` table, `v_live_navigator_feed` view | Exist; unused by Go code |

## 6. Known gaps

1. **First launch is empty.** `seed_on_startup` is false. `data/seed_deals.json` has 20 listings and only 3 evidence records, and loading it is untested.
2. **Single-venue grounding can misattribute.** Those pages may list other merchants ("Related Discounts" on military.com), and an offer citing one of them could pass under the page's merchant. Only the Jev check stands in the way.
3. **Location is optional but handled badly.** A missing location becomes 0,0 (`store.go`), the planner drops businesses without one, a metro filter hides unplaced local deals, and the promote UI cannot set one. Do not require a location: chains and "participating locations" are legitimate. The itinerary's Maps link likely includes 0,0 stops.
4. **Bulk promote guesses.** Missing year becomes 2026, missing category becomes `food_drink`, and scope comes from the page type. It marks every deal human-verified.
5. **Override usernames are not authenticated.** The server records its configured username, which says who runs the server, not who clicked. A login (for example Identity-Aware Proxy) would replace the source.
6. **Extraction varies.** The same military.com text gave 200 candidates in one run and 176 in another. The answer key (`make answer-key`, 20 offers, one run) is too small to measure this.
7. **Overpass scans are slow** (44s in one test), probably because the first endpoints time out.
8. **One offer can become two deals.** A page that states the same offer in two blocks (a title and a paragraph) yields two offers. In one sample Jev also held about 13 of 291 good-looking offers, mostly on its "supported" question.
9. **Retry cost:** re-running a page with unread sections calls Claude for every section.
