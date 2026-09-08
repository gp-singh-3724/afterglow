# Afterglow — Proof of Concept

**One sentence:** hand-collect real comments from three of her past Bmiss
streams, run them through the ranking and selection pipeline, render one recap
page, and watch her face when she reads it.

**Time budget:** one weekend. **Code written for Bmiss capture: none.**

---

## What the POC is actually testing

Not "can we get the data" — that is an engineering problem with known, if
tedious, solutions. Not "can we call a model" — that is a solved problem.

The POC tests **the only thing that can kill this project: whether a page of
your own chat's warmth, ranked and presented well, actually lands.**

That question is answerable with 400 comments in a spreadsheet. It does not
need an accessibility service, a Postgres instance, a Go server, or a deploy.
Every hour spent on those before this question is answered is an hour spent on
a product that might not work.

If the recap lands, the capture engineering is obviously worth doing.
If it doesn't, none of it was.

## Scope

### In

- **Input:** ~400–500 real comments hand-collected from **three** of her past
  streams into one JSONL/CSV file. Three, not one — cross-stream repetition is
  what makes the relationship signal real, and it is the part of the idea most
  likely to produce the moment that matters ("kai was at all three").
  Fields: `stream_id`, `handle`, `text`, `timestamp`. Typed, screenshotted and
  transcribed, whatever works. Manual is fine. Manual is the point.
- **Scoring:** derived relationship signals over the three streams — streams
  seen in, message count, first/last seen, returned-after-gap, first-time
  speaker. Deliberately simple; this is the idea being tested.
- **Prefilter:** dedupe, drop emote-only and one-word noise.
- **Selection:** one batched LLM call. Model selects and orders; it never
  authors. Provenance preserved — every quote traceable to a source row.
- **Hostile-read pass:** does any selected quote read as a crafted insult when
  displayed large? Manual review is acceptable at POC scale — read all of them.
- **Output:** one self-contained HTML file. Message of the night, the wall of
  5–8 more with who said them, who came back, new voices, streaks.

### Out — explicitly, and none of this is a gap

Bmiss capture automation · accessibility service · emulator work · Postgres ·
the Go server · deploy · OG images · email · Twitch · YouTube · multi-tenancy ·
auth · opt-out registry · anything with a channel cap

### Build

Whatever is fastest for a one-shot script — a single Python file reading the
CSV and writing HTML is entirely appropriate here. The Go service in CLAUDE.md
is for the product, not for this. **Do not build the POC inside the real
architecture.** Throwing it away is the plan.

## Success criteria

**Primary, and it is not a metric:** she reads it and it visibly means
something to her. You will know. This is better evidence than anything a
dashboard could tell you.

**Secondary — sanity checks on the pipeline:**

| Check | Bar |
|---|---|
| Quotes that are real, unaltered, correctly attributed | 100%, no exceptions |
| Selected quotes that survive a hostile read | 100% |
| Selected quotes she agrees are the good ones | most of them |
| The relationship ranking surfacing someone she'd have named herself | at least one |

**Failure looks like:** she says "that's nice" and puts the phone down. If that
happens, the idea is wrong in a way more engineering will not fix, and the
right response is to stop.

## What comes after — and this is the reason to do it first

The POC's output is **also the artifact you show the Bmiss team.** A rendered
recap built from their own platform's comments is a far better opening than a
description of one. Build it, then send it.

See `outreach/bmiss-proposal.md`.
