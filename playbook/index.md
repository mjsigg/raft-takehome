---
name: raft-takehome-playbook
description: Project-local operational playbook for raft-takehome. Consult with DEVLOG.md before working on the project.
---

# raft-takehome Playbook

## Conventions

Format:
- Co-locate entries by domain namespace under `playbook/<domain>/<entry>.md` (max 1–2 levels).
- Every entry has YAML frontmatter (`summary`, 3–5 `tags`) mirrored under **Topics** below.
- Chronological session progress, pivots, and next steps live in `../DEVLOG.md`.

## Active Footguns

- **Plain `docker compose up` in this working folder rebuilds the everyday stack.** The project name comes from the folder, so it reuses that stack's data. For a check, clone into a differently named folder or pass `-p`. Two stacks also cannot share the default ports (8080, 5433).
- **A scanned shop's offer can save with no map pin.** Symptom: promoted local offer has no location. Cause: coordinates need the offer's business name to equal the scanned shop's name, and extraction may use the page headline (Super Cobra, 2026-12-01). Workaround: correct the name on the card before promoting. Resolution: offer the scanned name on the card.
- **`make up-ai` can fail once with `dial unix docker.raw.sock: connect: connection refused`.** Seen twice on 2026-12-01 while rebuilding a running throwaway stack; the app container was left down, other stacks stayed up. Workaround: run it again, then check `/api/health`. Resolution: cause unknown.
- **Local Python `urllib` fails on most public sites here** (265 of 274 URL errors, cause not checked). A script that swallows errors then reports no matches. Workaround: fetch with `curl` and count failures.
- **DAV PDF: page 1 is still unread, and saved rows are still wrong.** Row pairing was fixed 2026-11-30 (match cell middles within `pdfRowTolerance`; golden test `ingest/source_pdf_golden_test.go` covers 68 rows on pages 2-5, was 23 wrong). Page loss is now reported as a `page_unread` section issue (test `source_pdf_pageloss_test.go`), and partial reads are not reused. Still open: page 1 cannot be read (`stream not present`). At least 5 saved listings are wrong (newer O’Charley’s, Perkins, Sports Clips; Levi’s; Goodyear). A DAV rescan changes block text, so promoting after it can duplicate listings. Only this one layout is tested.
- **A text-format change duplicates saved offers.** Symptom: two near-identical listings from one page (9 DAV businesses). `OfferKey` hashes block text, and a second offer from the same page is allowed. Likely trigger: promotions from an earlier extraction and the new one, about 10s apart. Resolution: on rescan, show changed offers for update instead of inserting.
- **Local server output is lost when the terminal closes.** Symptom: a source run ends with no outcome and no log explains why (2026-11-29, 110 Grill child run). Workaround: start the server with `make run` or `make run-ai` so output lands in `backend/logs/server.log`. Resolution: find out why that server process stopped; the cause is still unknown.

- **`bws run` fails with "Missing access token".** The token is not in the shell. Use `make up-ai` or `make run-ai`, which read the `bws-access-token` Keychain item. Resolution: none needed while the Makefile is used.
- **A model reply can stop early and look valid.** Symptom: several merchants in a row are missing with no error (military.com, 2026-11-29). Workaround: sections with skipped blocks are read once more; check the coverage list under Normalize. One or two missed offers can still slip by.
- **Claude sometimes hits the output limit on dense sections** (`stop_reason="max_tokens"`, VA pages). The section is split and retried once; a section problem is shown if that fails too.
- **Testing in the browser leaves state behind.** A test override, promotion, or tab reload on 8091 changes what the next person sees. Say what was left, or use a throwaway Compose project.

## Topics

### Architecture & Design
- [decisions.md](architecture/decisions.md) — Current architecture, pipeline rules, config and access decisions, and what is built versus not built for Veterans Day Planner & Navigator. (`architecture`, `pipeline`, `go`, `react`, `postgres`, `jev`, `claude`, `config`)

### Design
- [resolve-with-ai.md](design/resolve-with-ai.md) — "Resolve with AI" (second pass plus child check): design, what is built, and trial results. Open before changing it. (`resolver`, `second-pass`, `sonnet`, `child-link`, `parse`)
- [trip-planner.md](design/trip-planner.md) — Trip planner (conditions popup, saved trips, regenerate pipeline) and the data limits it must work within. Open before changing Plan route. (`planner`, `trips`, `itinerary`, `weather`, `locations`)
- [x-discovery.md](design/x-discovery.md) — X search access, geographic coverage limits, and a proposed trial for finding independent merchants' Veterans Day offers. (`discovery`, `social`, `archive`, `overpass`)
- [social-discovery.md](design/social-discovery.md) — Free alternatives to X for finding local offers, access requirements, and the San Antonio Bluesky sample. (`discovery`, `social`, `overpass`, `bluesky`)

### Operations
- [local-runs.md](ops/local-runs.md) — How to start, rebuild, test, inspect, and stop the app locally with Docker. Open before running or rebuilding anything. (`docker`, `compose`, `make`, `ports`, `testing`)
- [gcp-hosting.md](ops/gcp-hosting.md) — State of the optional Cloud Run deployment, what exists in GCP, and what is left. (`cloud-run`, `cloud-sql`, `deploy`, `secrets`, `demo`)

### Challenge & Requirements
- [brief.md](challenge/brief.md) — RAFT Full Stack Tech Challenge requirements, preferred stack, and submission checklist. (`raft`, `requirements`, `submission`, `checklist`)
