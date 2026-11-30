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
- **Haiku adds unstated dates and puts service modes in location.** Symptom: fields removed, or "Dine-in only" shown as a place. Dropped merchant labels no longer reject offers. Workaround: check fields before promoting. Resolution: DEVLOG next step 1; measure with `make answer-key`.

## Topics

### Architecture & Design
- [decisions.md](architecture/decisions.md) — Current architecture, pipeline rules, config and access decisions, and what is built versus not built for Veterans Day Planner & Navigator. (`architecture`, `pipeline`, `go`, `react`, `postgres`, `jev`, `claude`, `config`)

### Operations
- [gcp-hosting.md](ops/gcp-hosting.md) — State of the optional Cloud Run deployment, what exists in GCP, and what is left. (`cloud-run`, `cloud-sql`, `deploy`, `secrets`, `demo`)

### Challenge & Requirements
- [brief.md](challenge/brief.md) — RAFT Full Stack Tech Challenge requirements, preferred stack, and submission checklist. (`raft`, `requirements`, `submission`, `checklist`)
