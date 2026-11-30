---
summary: Agreed design for the "Resolve with AI" button (second pass plus child check). Open before building it.
tags: [resolver, second-pass, sonnet, child-link, parse]
---

# Resolve with AI

**State (2026-11-30): agreed in conversation, not built.** It replaces "Deep-check child" and "Re-check child".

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
One Sonnet call per offer, concurrent up to a limit, isolated failures, results streamed, **one save at the end** (all candidates share one JSON column, so separate saves could overwrite each other). The request carries the content hash; refuse it if the page changed. Reuse the run lifecycle. Proposed cap: 20 offers per request (not yet confirmed by Michael).

## Prompt tried (Sonnet, 6 calls: 4 right, 1 refused by the parser, 1 wrong)
It used quotes; change it to cite block IDs like `citationInstructions`.

    An earlier pass extracted "offer" from page_text. It was flagged for "problem". Re-read page_text and return one verdict.
    fixed: page_text clearly states a Veterans Day or military offer. Return the complete corrected offer.
    not_an_offer: page_text shows this is not a Veterans Day or military offer. Return null for offer.
    cannot_tell: page_text does not settle who makes the offer or what it is. Return null for offer.
    observed_merchant is the business as the page names it, never a section heading, category, or partial name.
    Change only what page_text contradicts or completes. Never invent a value to make the offer fit.

## Build order
1. Typed resolver and parser with tests.
2. Live trial on about 8 real flagged offers, including ones that must **not** be fixed (Nike 10%, the Alamo concert). Show Michael before adding a button. Good fix cases: Hacienda's, Einstein Bros., and Ted's Bulletin on Dinova.
3. Endpoint, then the button and "Resolve all flagged".

Later idea: follow child links by need (held, warned, or missing dates) instead of the first three.
