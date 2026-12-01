---
summary: Trip planner (conditions popup, saved trips, regenerate pipeline) and the data limits it must work within. Open before changing Plan route.
tags: [planner, trips, itinerary, weather, locations]
---

# Trip planner (2026-11-30)

## Built
- **Plan route** opens a conditions pop-up: metro, categories, 3/5/8 stops, optional held ID, active only. Conditions persist until reload; the result has **Change conditions & regenerate**.
- **2026-12-01:** dollar-value estimates and the priority choice were removed (guesses from offer text; a price could read as savings). Older notes below about value ranking describe the previous design.
- Not built: saved trips and versions, questions about trips, the staged pipeline, stop locations, shortest trip, past weather.
- Fixed with it: a metro filter dropped every chain deal; picks were alphabetical when time windows were unknown; the Maps link used 0,0 for unlocated stops; the briefing failed with "empty response content".
- **Plotted routes:** `start` (metro center, searched place or map center) triggers a location lookup (Geoapify since 2026-12-01; originally Overpass) for the 60 best-ranked businesses within about 15 miles (`ingest/branches.go`). Only stops with a branch are kept, one per building; ties go to the nearer; order is nearest-next in straight lines. Branches are name matches, not confirmed offers.
- **Factors are shown** (`ai/factors.go`): used, context or not checked. Past Nov 11 weather is context only. Traffic and news are not checked; no traffic-volume source exists (requested 2026-12-01: recent daily volumes). Stops carry `listing_id` and `evidence_url`.
- **Wanted, not built:** saved trips re-checked against conditions for their date (historical, forecast, current), including news. Nov 11, 2026 has passed.
- **Scheduling (`ai/schedule.go`):** one clear offer time limit and simple OSM `opening_hours` (no holiday or season rules) restrict when a stop can start; anything else is unknown and unrestricted. Travel is straight line ×1.3 at 27 mph, plus assumed dwell. Every order of up to 8 stops is tried. Trip date is the next Nov 11 (2027).
- **Limits:** only the top 60 ranked businesses are searched for a nearby branch. Ranking is years on record and most businesses tie, so that cut is alphabetical.

## Request
- **Plan route** opens a popup of conditions first.
- **2026-12-01:** dollar-value estimates and the priority choice were removed (guesses from offer text; a price could read as savings). Older notes below about value ranking describe the previous design.
- Saved trips can be reopened, iterated, and used as context for questions. Registered metros are selectable.
- Clickable factors: most money, shortest trip, past weather.
- Each trip runs a pipeline that can be regenerated on demand.

## Data limits (checked 2026-11-30)
- **No locations:** 277 listings, 0 with `location_id`; `locations` is empty. Without coordinates, travel cannot rank stops.
- With only unlocated deals, local-scope deals have no metro. Metros then get the same national candidates (read from code, not run).
- **History is thin:** listing years are 2021 (23) and 2026 (254).
- **Weather:** Open-Meteo Nov 11 history cached in `area_weather`. The factor applies to attractions only.
- **Itinerary:** Go picks the stops; Claude writes a two-sentence briefing. No plan is saved.

## Design
- **Conditions:** area (registered metro or map area), start point, hours, categories, ID carried (optional: blank filters nothing, and each stop still shows its known ID requirement), (original design, partly not built) priority (most value, shortest travel, most reliable, balanced), past weather on or off.
- **Trip:** saved conditions plus numbered versions. Each version keeps its result and the data it used. Regenerate adds a version.
- **Stages:** collect deals, find stop locations, score, order route, explain. Each reports status like the source pipeline.
- Go computes every number and the stop order. Claude explains and answers questions about selected trips.
- Label estimates, and label name-matched branches as not confirmed for that address.

## Open
- Stop locations: find the nearest OSM branch by brand name at generation time (recommended), or use only confirmed addresses (none today).
- The hosted overlay is `read_only`: decide whether the demo can save trips.
- **Saved places (2026-12-01):** `ingest/places.go` and `server/stop_lookup.go`. `found_places` holds scan and name-search results; `place_searches` records searched names, including misses, so they are not repeated. Shop locations are saved on the business, not the listing, to avoid duplicate listings.
- **Geoapify (2026-12-01):** `ingest/geoapify.go`, one geocoding request per name, 4/s. The key goes in the URL, so errors are stripped of it (tested). Google Places was rejected: its terms forbid use with a non-Google map and saving names and addresses.
