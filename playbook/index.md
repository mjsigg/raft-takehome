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

*(None currently open.)*

## Topics

### Architecture & Design
- [decisions.md](architecture/decisions.md) — Living architecture decisions, locked-in stack choices, and open design tradeoffs. (`architecture`, `stack`, `tradeoffs`, `postgres`, `docker`)

### Challenge & Requirements
- [brief.md](challenge/brief.md) — RAFT Full Stack Tech Challenge requirements, preferred stack, and submission checklist. (`raft`, `requirements`, `submission`, `checklist`)
