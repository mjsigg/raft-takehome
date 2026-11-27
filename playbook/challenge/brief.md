---
summary: RAFT Full Stack Tech Challenge requirements, preferred stack, and submission checklist.
tags: [raft, requirements, submission, checklist]
---

# RAFT Full Stack Tech Challenge Brief

Source: https://gist.github.com/wclem4/8dfd06dd8b71076e02c2770772f70277

## Goal

Build a small full-stack application that ingests a real dataset and helps a user **understand what's happening** in the data, augmented (not replaced) by an **AI-backed insight layer**.

Evaluation emphasis: **how you think, design, and make tradeoffs**, including thoughtful side paths or documented extensions.

## Preferred Stack

*(No penalty for alternatives if justified.)*
- **Frontend:** TypeScript / React
- **Backend:** Golang / Any JVM Language / Node
- **Database:** PostgreSQL

## Core Requirements

1. **Dataset:** Real dataset (time-based, event-based, geospatial, etc.) from public API, static file, or generated. *Bonus:* live stream (TCP/UDP/WS/SSE).
2. **Ingestion & Processing:** Load/parse, normalize into internal structure, and perform non-trivial processing (aggregation, filtering, grouping, comparison — not just raw display).
3. **User Interface:** At least **two different representations** of the data (e.g., chart + table, map + timeline, summary metrics + drill-down).
4. **AI Insight Layer:**
   - Any provider (Claude or OpenAI preferred).
   - Operates on **structured/processed** data produced by the app (not raw unprocessed input).
   - Must include a **human-in-the-loop** element (inputs, controls, constraints, or feedback shaping how AI is used, scoped, or interpreted).

## Submission Checklist

- [ ] Working application (local or hosted)
- [ ] Docker Compose for local deployment
- [ ] Clear `README.md` with setup instructions + design notes/tradeoffs
- [ ] Grant GitHub read access to:
  - `wclem4`
  - `omnipresent07`
  - `JacobTyo`
  - `ryansalcido`
  - `slaplante-raft`
- [ ] *(Optional bonus)* Publicly accessible hosted version
- [ ] *(Optional bonus)* Brief demo video walking through the app
