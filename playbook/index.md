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

## Topics

### Architecture & Design
- [decisions.md](architecture/decisions.md) — Living architecture decisions, locked-in stack choices, and open design tradeoffs. (`architecture`, `stack`, `tradeoffs`, `postgres`, `docker`)
  - [First-Pass Map POC](architecture/decisions.md#7-first-pass-map-poc-database-free) — Run place discovery locally and troubleshoot Overpass failures.
  - [First Deal Source](architecture/decisions.md#8-first-deal-source-va-news-veterans-day-2026) — Run VA News ingestion and inspect evidence for Veterans Day 2026.
  - [Public Source URL Intake](architecture/decisions.md#9-public-source-url-intake) — Register public pages and review grounded offer candidates as JSON.

### Challenge & Requirements
- [brief.md](challenge/brief.md) — RAFT Full Stack Tech Challenge requirements, preferred stack, and submission checklist. (`raft`, `requirements`, `submission`, `checklist`)
