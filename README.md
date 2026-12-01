# Veterans Day Planner & Navigator

Veterans Day offers are scattered across roundup articles, news pages, PDFs, and business websites. This app collects them with their sources, shows what has been saved about each one, and helps a veteran plan a day around them. It also shows what was **not** checked.

**Stack:** Go, PostgreSQL 16, React 18 + TypeScript + Leaflet, Docker Compose.

---

## Quick start

Only Docker is needed.

```bash
docker compose up --build
```

Open **http://localhost:8080**. The app uses port 8080, and its database is published on 5433 for local tools. If either is taken: `APP_PORT=8081 POSTGRES_PORT=5434 docker compose up --build`.

An empty database is loaded with starter data, so the map, deal list, and trip planner work with no API keys.

### Adding keys

Create a `.env` file in the project root, then run the same command. Compose reads it; git and the Docker image ignore it. Exported shell variables also work.

```bash
ANTHROPIC_API_KEY=your-key   # offer extraction, web search, AI report highlights
TYPESAFE_API_KEY=your-key    # optional: Jev page and offer checks
GEOAPIFY_KEY=your-key        # optional: trip locations and the shop scan (free plan)
YOUTUBE_API_KEY=your-key     # optional: YouTube search
```

| Without | What happens |
| :--- | :--- |
| `ANTHROPIC_API_KEY` | **The AI features are off.** The app chooses the trip report highlights itself, no offers are extracted from pages, and web search is unavailable. |
| `TYPESAFE_API_KEY` | A keyword check replaces Jev's page check. Extracted offers are not judged a second time. |
| `GEOAPIFY_KEY` | Trips use only saved locations and say so. The shop scan is disabled; pasting a website still works. |
| `YOUTUBE_API_KEY` | YouTube search is disabled. |

**To evaluate the AI layer, set `ANTHROPIC_API_KEY`.** Keys cost money to use; checking a large roundup page makes many model calls.

### A five-minute walkthrough

1. **Browse.** Filter the map and deal list by metro, category, radius, and status. Each offer links to its source and shows which years are saved for that business.
2. **Plan a trip.** Select **Plan route (AI)**, choose categories, up to 3, 5, or 8 stops, any ID you carry, whether to include unverified offers, and what the report highlights should focus on. The **trip report** opens with highlights and anything that failed, then **Check before you go**, **How this trip was built**, **Past November 11 weather**, and **Offer history for your stops**.
3. **Add data** (needs a Claude key). In **Find & Add Deals**, pick a preset or paste a URL. Watch the five stages run, then review each offer beside the quoted source text before saving it.
4. **Try the safeguards.** `example.com` is blocked by the page check. An offer the checks doubt goes to **Needs Review**, where a person can override it; the override is recorded.

---

## How it maps to the challenge

| Requirement | In this app |
| :--- | :--- |
| Real dataset | Veterans Day offers from public web pages, PDFs, and posts: time-based (by year), geospatial, and event-based. Sourced starter data is included. |
| Ingestion and processing | Fetch, extract text, split into cited blocks, extract structured offers, check them, deduplicate, group by business and year, rate saved history, filter, rank, and schedule |
| Two or more representations | Map; deal list with detail pop-ups; trip itinerary with a numbered route; trip report with tables for past weather and how offers narrowed, and offers by year |
| AI on structured data | AI chooses report highlights from sentences the app writes from the structured trip data |
| Human in the loop | The user sets the trip conditions and the highlight focus; a person reviews, overrides, or dismisses extracted offers before they are saved |
| Bonus: live data feed | **Not implemented.** Server-sent events report the progress of source checks and trip building; they do not feed in a live dataset. |

---

## Data

### Starter data

[data/seed_deals.json](data/seed_deals.json): 12 offers for Veterans Day 2026 (4 local places in San Antonio and Norfolk, 8 national) and 2021 records for 7 national chains.

- Each record links its source and quotes it. On 2026-12-01 a script found each quote word for word on that page.
- An AI assistant wrote the summaries. **No person has confirmed the offers with the businesses**, so none carries a Human or AI badge. Confirm before going.
- Sources: official venue pages, the VA's 2026 list, a Blue Star Families list, and a 2021 Focus Daily News article.
- Local places have coordinates from a map lookup. That does not show the place honors an offer. National offers have no saved location.
- No San Diego local offer is included, because no 2026 source for one could be verified.

It loads only into a database with no businesses. `SEED_ON_STARTUP=false` starts empty. `docker compose down -v` **deletes all stored data**.

### What the data can and cannot tell you

This is a collection of offers that were found, not every offer that exists. It can show what is saved and which source supports it. It cannot show whether offers are growing, which city has more, or whether a business honored one.

**History strength** counts the years in which the app has an active listing for a business: Low is 1, Medium 2, High 3 or more. The years need not be consecutive, the years are always shown, and a missing year may only mean nothing was collected.

---

## Ingestion pipeline

```text
URL, search result, or scanned shop website
  1. VerifyURL          public addresses and standard ports only
  2. Extract            clean text, cited blocks, content hash
  3. VerifyContent      Jev: is this page about relevant offers?   (keyword check without a key)
  4. Normalize          Claude: structured offers that cite page blocks; Jev judges each one
  5. CompareAndPromote  a person reviews, then saves to PostgreSQL
```

- **Citations.** An offer must cite real blocks from the page, and those blocks or their headings must name the merchant. Otherwise it goes to Needs Review.
- **Unsupported details are removed.** A date, year, ID requirement, or location that the cited blocks do not state is dropped and flagged. The offer is kept.
- **Failures stay local.** Problems are recorded at the level they affect: run, page section, offer, or field. One failed section does not stop the others.
- **Years are not assumed.** If neither the offer nor its page gives a year, a reviewer must choose one before saving. An older year shows a warning. (A year can come from the page as a whole, so check it.)
- **Large pages** are split along headings and read in parallel, within limits in [config/app.yaml](config/app.yaml).
- **Unchanged pages** reuse the last result, matched by content hash, unless that result was incomplete, nothing passed, or a person had overridden the page check.
- **Linked pages** are followed one level deep, a limited number per run.
- **Resolve with AI** asks a second model to fix a held offer. Every changed value must cite a block, and a person sees the old and new values before accepting.

"Passed" means an offer is cited, names its merchant, and was not doubted. It does **not** mean the offer is complete, correctly classified, or true.

---

## How AI is used

| Step | Model | Input | Control |
| :--- | :--- | :--- | :--- |
| Page check | Jev | Cleaned page text | A person can override a block |
| Offer extraction | Claude Haiku (selectable) | Numbered text blocks | Output must match a schema and cite blocks |
| Offer judging | Jev | The offer and page text | Doubted offers are held for a person |
| Resolve with AI | Claude Sonnet, then Jev | The offer and its cited pages | A person accepts or rejects the changes |
| Web search | Claude with web search | A place or merchant | Results are leads, and still go through the pipeline |
| **Trip report highlights** | Claude Haiku | **Sentences the app wrote from structured trip data**, and the chosen focus | The user picks the focus; the model returns only sentence IDs |

The brief's rule that AI works on structured data applies to the **insight layer**, the report highlights. Extraction necessarily reads page text; its job is to produce that structured data, which code then checks.

**Code filters, ranks, schedules, and writes the trip report.** An earlier version had Claude write a short free-text briefing. It often ran longer than asked and sometimes advised bringing ID when none was recorded, so it was replaced. Now the model picks up to four of the app's sentences for the chosen focus and returns only their IDs. It cannot add a fact. It can still choose a less useful set, and with few sentences its choice may differ little from the app's own. If it fails, or there is no key, the app chooses and says so.

### The trip report

| Section | Shows |
| :--- | :--- |
| At a glance | Stops, straight-line miles, steps failed or partial, and highlights |
| Check before you go | Each stop's gaps: ID not recorded, hours missing or unchecked, name-matched location, missing source |
| How this trip was built | Each step as done, partial, failed, not run, or not checked; offers removed by each condition; businesses matched, located, and chosen; what shaped the plan |
| Past November 11 weather | High, low, and precipitation for each sampled year. Not a forecast, and it does not change the route |
| Offer history | Each stop's saved offers by year with sources. A missing year may only mean nothing was collected |

---

## How trips are planned

- Only offers marked active are planned unless **Include unverified offers** is ticked. Retracted and conflicting offers are never planned. "Active" is a saved status, not proof an offer applies today.
- Businesses are ranked by years on record. Most tie, so alphabetical order or distance often decides.
- With a starting point, only the top 60 ranked businesses are searched for a location within about 15 miles.
- Stops are added while they fit the schedule, then ordered to fit known time limits and finish early. This does not find the best possible set of stops, and there is no end time.
- Travel time is estimated from straight-line distance. Roads, traffic, and news are not checked.
- Opening hours, where listed, are usual hours from OpenStreetMap and are not checked for November 11. A branch matched by name may not honor the offer.
- Past November 11 weather ([Open-Meteo](https://open-meteo.com/)) is context only.
- The trip date is the next November 11.

---

## Design decisions and tradeoffs

| Decision | Why | What it costs |
| :--- | :--- | :--- |
| A person saves every offer | Extraction makes mistakes, and a wrong offer sends someone on a wasted trip | More effort. A bulk save marks every selected offer as human-verified, which says someone clicked, not that each was read closely. |
| A relevance check (Jev) before extraction (Claude) | Avoids extracting from pages that are not about relevant offers | It can wrongly block a useful page, hence the override. Savings and speed were not measured. |
| Extracted values must cite page blocks | A reviewer can compare each offer with its source | Some valid offers are held, for example when the cited text omits the merchant's name. A citation does not prove the reading is right. |
| Code plans and writes the report; AI only chooses highlights | Repeatable, testable, and works without a model; the model cannot add a fact | A smaller role for AI, with no free-form explanation |
| A full report instead of a trip chat | A chat that classified questions was built and tried, then replaced: a report shows everything without the user needing to know what to ask | No way to ask a follow-up question |
| Removed unsupported analytics | Dollar values, a "best city" ranking, participation probabilities, and a traffic multiplier were built, then removed because the collected data could not support them. The open Ask Planner chat was removed along with them. | Less to explore. This is the app's weakest area today. |
| Years shown instead of a reliability score | "2 years: 2021, 2026" can be checked; a score implies knowledge the data lacks | Less of a quick signal |
| Geoapify instead of public Overpass servers | The public servers repeatedly timed out or returned errors | Needs a key, and name searches miss many places |
| One Go server serves the API and the web app | Two containers, simple to run | Source-check state assumes one app instance |
| Migrations run at startup; settings in YAML, secrets in the environment | One command to start; startup rejects bad settings | Not how a multi-instance production rollout would work |
| One shared login for the hosted demo | Quick for a small group of testers, with no account system | Cannot tell testers apart or remove one person's access |

More detail: [architecture and decisions](playbook/architecture/decisions.md). The build journal is in [DEVLOG.md](DEVLOG.md).

---

## Side paths and experiments

| Exploration | State | What was learned |
| :--- | :--- | :--- |
| [Resolve with AI](playbook/design/resolve-with-ai.md) | Built | In a first trial it swapped one offer (an Alamo concert) for another (admission). After new rules, a 22-offer set had 0 of 11 wrong fixes and 8 of 8 expected ones. The rules were tuned on the first run and an AI chose the cases, so this is not an independent measure. Jev's second check also proved unstable. |
| [Bluesky and YouTube search](playbook/design/social-discovery.md) | Built, as on-request lead search | One Bluesky sample for San Antonio had no direct merchant offer in its first 10 results. Live YouTube search was not tested with a key. |
| [Instagram, Threads, Facebook, Nextdoor](playbook/design/social-discovery.md) and [X](playbook/design/x-discovery.md) | Researched, not built | Access, approval, cost, or terms limit each |
| Local shop scan for independent merchants | Built, optional | Finds businesses to check, not offers. In a spot check, few homepages stated any military offer. |
| [Trip planner design](playbook/design/trip-planner.md) | Partly built | Saved trips, conditions for a trip date, and questions about trips remain ideas |

### Next directions (not built)

1. **Data overview:** counts by category, source, and status, with a "check before you go" list of missing ID, hours, and location.
2. **Compare years:** the same business's 2021 and 2026 saved offers side by side, with both sources.
3. **Ask the data:** a question becomes visible filters the user can correct, code computes the answer over saved offers, and city comparisons carry coverage warnings. Dollar values would need sourced prices.
4. **A real live feed** (for example a WebSocket post stream) creating unverified leads for review.
5. Offer the scanned shop's name on the review card, and add individual accounts.

---

## Known limits

- **Most saved offers have no map location.** A local offer gets a scanned shop's coordinates only when its business name equals the scanned name and its website matches. Extraction may use a page headline instead, so correct the name before saving.
- A page that lists other merchants' offers can lead to an offer filed under the wrong merchant. The Jev check is the main guard.
- Bulk save fills a missing category with `food_drink` and takes a missing scope from the page type.
- One offer stated twice on a page can be saved twice, and a change in how page text is split can duplicate saved offers.
- Extraction varies between runs: the same large page gave 200 and 176 offers. The labeled test set (20 offers) is too small to measure accuracy.
- PDF support is tested on one layout. On the DAV 2026 PDF, page 1 cannot be read; the app reports it.
- At most five source checks run at once, shared by all users.
- Override records name the server's configured user, not the person who clicked.
- Unused code remains from earlier designs: reliability scoring, triage, and live-update endpoints with no UI.

---

## Configuration, access, and secrets

- Settings are in [config/app.yaml](config/app.yaml). `APP_CONFIG_OVERLAY` selects [compose.yaml](config/compose.yaml) or [gcp.yaml](config/gcp.yaml).
- `server.access` controls who can use the server:

| Mode | Behavior |
| :--- | :--- |
| `local` | Changes accepted from loopback clients |
| `local_container` | Changes accepted through localhost URLs (Compose) |
| `password` | Every request, including reads, needs one shared login (`APP_LOGIN_USER`, and `APP_LOGIN_PASSWORD` of 16+ characters). The server will not start without it. For HTTPS hosting; there is no lockout, so use a random password. |
| `read_only` | No changes or AI calls through POST requests. Saved checks and events stay readable. |

- Cross-site browser requests that change data are refused.
- Page fetching accepts only public addresses and ports 80 and 443, to guard against server-side request forgery.
- Secrets are plain environment variables. Nothing requires Bitwarden. The author's setup injects them with Bitwarden Secrets Manager (`make up-ai`, or `bws run`).

### Hosted demo (optional)

Docker Compose is the main way to run the app. For a short demo with a few testers, the same container also runs on Google Cloud with the [gcp.yaml](config/gcp.yaml) overlay. Any link and password are shared separately and are not stored in this repository.

| Choice | Why | What it costs |
| :--- | :--- | :--- |
| Cloud Run | Runs the same Dockerfile with HTTPS and no server to manage | A request after an idle period can be slower while an instance starts |
| One instance at most | Source-check state assumes one app instance: startup marks unfinished checks as interrupted | Limited capacity. At most five source checks run at once, shared by all testers. |
| Cloud SQL for PostgreSQL | The same database engine as local; added data survives redeploys. Chosen over free tiers that suspend, so the demo stays up. | Charges while it runs, even when idle. Removing the app does not stop it. |
| Secret Manager plus Bitwarden | Google holds the Bitwarden access token and the demo password; the app reads its other secrets from Bitwarden, as in local development | Startup depends on two secret services, and that token reaches every secret it was granted |
| One shared login | Testers can use every feature without an account system, while strangers cannot spend AI budget or change data | Cannot tell testers apart or remove one person's access. There is no lockout. |
| Reachable by link, with the login on every request | Testers need no Google account | The app's own login is the only barrier |
| Manual deploy from a clean clone | Simple for a short demo, and local files stay out of the upload | No deploy pipeline or infrastructure as code |

Setup and redeploy steps are in the [hosting notes](playbook/ops/gcp-hosting.md).

---

## API

Routes are listed in [backend/server/routes.go](backend/server/routes.go). The main ones:

| Method and path | Purpose |
| :--- | :--- |
| `GET /api/health` | Status and active AI providers |
| `GET /api/deals`, `GET /api/metros` | Saved deals and supported metros |
| `POST /api/ai/itinerary` | Build a trip; can stream build steps |
| `GET`, `POST /api/source-documents` | List source checks; run the pipeline, with optional progress stream |
| `POST /api/source-documents/{id}/promote` | Save a reviewed offer |
| `POST /api/source-documents/{id}/resolve`, `.../resolve/accept` | Propose fixes for held offers; accept one |
| `POST /api/sources/discover` | Search for source pages |
| `POST /api/sources/scan-area`, `.../enrich-socials` | Find nearby businesses and their social links |
| `GET /api/geocode` | Place search ([Nominatim](https://operations.osmfoundation.org/policies/nominatim/)) |
| `GET /api/events` | Recent server activity |

Map and location data © [OpenStreetMap contributors](https://www.openstreetmap.org/copyright).

---

## Development and tests

`make` lists the targets.

| Command | Does |
| :--- | :--- |
| `make up` / `make down` | Start without keys / stop and keep data |
| `make up-ai` | Start with keys from Bitwarden |
| `make run` / `make run-ai` | Run the server on the host, with Postgres in Docker |
| `make test` | Go vet and race tests, including database tests in a temporary database, plus the TypeScript check. Needs Docker, Node, and Go 1.26 (Go 1.21 or later downloads it automatically). |
| `make answer-key` | Grade live extraction against labeled offers (paid calls) |

`make` defaults to app port 8080 and database port 5433. The tests include a recorded trace of pipeline outcomes and a golden test for PDF row pairing.
