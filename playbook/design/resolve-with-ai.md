---
summary: "\"Resolve with AI\" (second pass plus child check): design, what is built, and trial results. Open before changing it."
tags: [resolver, second-pass, sonnet, child-link, parse]
---

# Resolve with AI

**State (2026-11-30):** End-to-end built and verified (edits-only + assessment flow, Jev edit-confidence scoring, `POST /api/source-documents/{id}/resolve`, `POST /api/source-documents/{id}/resolve/accept`, linked-page evidence saved at promotion, inline reconciliation panel with **Resolve with AI**, **Resolve all flagged** (cap 20), and **Accept & Apply Diff**; old Deep-check/Re-check child buttons removed). Auto-resolve deliberately skipped so a person always reviews and accepts.

- `backend/ingest/source_resolve.go`: types, edits-only + assessment prompt, `ParseResolution` (rejects redemption-only strings for `location_scope`), `resolveOffer` (skips Jev on 0 edits; runs `OfferJudge` + `EditJudge` on 1+ edits).
- `backend/ai/ai.go` & `backend/ai/jev.go`: `EditJudge` / `JevClient.JudgeResolution` (`edits_supported`, `same_offer`, `fixes_problem`, `confidence = min`). Live 14-case trial (2026-11-30): 7 good edits scored `0.85–0.92`, 6 semantic bad edits scored `0.02–0.32`; redemption-mode-as-location caught deterministically in Go.
- `backend/ingest/source_resolve_run.go`: `BeginResolve`, `Resolve`, single save, and `AcceptResolution`.
- `backend/ingest/promote.go`: saves `LinkedEvidence` as a second `source_evidence` row (`official_brand`) alongside primary page evidence at promotion.
- `frontend/src/source-intake.tsx` & `frontend/src/styles.css`: inline reconciliation panel inside offer cards with assessment, Jev confidence badge, `old → new` diff + source snippets, side-by-side conflicts for `pages_disagree`, and **Accept & Apply Diff**.

## What it does
1. Read the offer's blocks on its page, plus its linked page if there is one. If the link fails, continue with the page alone.
2. Ask Sonnet (`ai.claude_model`) to resolve the hold reason, the warning, and missing fields.
3. Parse the reply. Every changed value must cite a real block from either page.
4. Jev re-checks the result (`judgeOffers`).
5. Show old -> new with each source. A person accepts, then promotes. It never promotes or overwrites a person's edits.

## Results (one sealed type)
`Fixed` (moves to Ready once accepted), `PagesDisagree` (both values and sources; the person chooses), `NotAnOffer` (reason), `CannotTell` (what is missing).

## Rules
- **Same offer:** a fix keeps at least one of the original offer blocks. In a trial, Sonnet replaced the Alamo concert with the Alamo admission offer.
- Go computes the diff; the model does not describe its own change.
- Evidence is saved from both pages. Today the child check copies values onto the card, can overwrite year, scope, and category, and saves only the parent page as evidence.
- Prompt and schema stay in Go: they are one contract with the parser. Model, concurrency, and caps go in YAML.

## Endpoint
One Sonnet call per offer, concurrent up to a limit, isolated failures, results streamed, **one save at the end** (all candidates share one JSON column, so separate saves could overwrite each other). The request carries the content hash; refuse it if the page changed. Reuse the run lifecycle. Cap: 20 offers per request.

## Trial (2026-11-30, Sonnet, saved pages from `raft-test`, pass bar set before each run)

| Run | Must not be fixed | Should be fixed | Notes |
| :--- | :--- | :--- | :--- |
| 1 (13 offers) | **1 of 5 fixed** | 3 of 5 | The Alamo concert was swapped for admission **again**: it cited `b1 b2 b3`, so "keep one original block" passed, and Jev passed it too. 2 refused for rewording without a source. |
| 2 (22 offers) | 0 of 11 | 8 of 8 | After the rules below. 9 offers were unused before. |
| 3 (same 22, final prompt) | 0 of 11 | 8 of 8 | Repeat. |

"Should be fixed" counts `fixed` and `pages_disagree` (Margaritas: "50% off an entree" against "50% off their check"). Claude chose the cases and wrote the expected answers. The Alamo concert case was rebuilt by hand from its block. The run 2 rules were tuned on run 1. SONIC came back `not_an_offer` because any guest gets it, which is right. American Forces Travel (debatable) was fixed.

**Same offer, as built:** keep an original offer block; newly cite no block that states another saved offer; a new summary must be sourced from an original offer block. The concert is caught by the second rule. If admission had not been extracted, only the third would catch it (tested, not seen live).

**Uncited change:** dropped and listed, the saved value stays. **Prompt:** "Veterans Day or military offer" became Veterans Day only, or Nike 10% would pass.

**Open: Jev's re-check is unstable.** The same unchanged offer passed or was held depending on which extra blocks the fix cited (Ted's: clean, clean, held; Einstein: refused, held, clean; American Forces Travel: held, clean, clean). So a fix with no changed value can clear a hold only by citing more. See DEVLOG for the choice.

## Build order
1. Done. Typed resolver and parser with tests.
2. Done, waiting for author review. Live trial on about 8 real flagged offers, including ones that must **not** be fixed (Nike 10%, the Alamo concert). Show the author before adding a button. Good fix cases: Hacienda's, Einstein Bros., and Ted's Bulletin on Dinova.
3. Endpoint done. Next: accept, linked evidence at promotion, then the button and "Resolve all flagged".

Later idea: follow child links by need (held, warned, or missing dates) instead of the first three.
