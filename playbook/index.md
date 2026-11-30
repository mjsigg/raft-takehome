---
name: raft-takehome-playbook
description: Project-local operational playbook for raft-takehome. Consult alongside ~/workspace/first-mate/playbook/index.md and DEVLOG.md on every fresh session.
---

# raft-takehome Playbook

## Conventions

Follows the global playbook format (`~/workspace/first-mate/playbook/index.md`):
- Co-locate entries by domain namespace under `playbook/<domain>/<entry>.md` (max 1–2 levels).
- Every entry has YAML frontmatter (`summary`, 3–5 `tags`) mirrored under **Topics** below.
- Chronological session progress, pivots, and next steps live in `../DEVLOG.md`.

## Active Footguns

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

### Operations
- [local-runs.md](ops/local-runs.md) — How to start, rebuild, test, inspect, and stop the app locally with Docker. Open before running or rebuilding anything. (`docker`, `compose`, `make`, `ports`, `testing`)
- [gcp-hosting.md](ops/gcp-hosting.md) — State of the optional Cloud Run deployment, what exists in GCP, and what is left. (`cloud-run`, `cloud-sql`, `deploy`, `secrets`, `demo`)

### Challenge & Requirements
- [brief.md](challenge/brief.md) — RAFT Full Stack Tech Challenge requirements, preferred stack, and submission checklist. (`raft`, `requirements`, `submission`, `checklist`)
