# CLAUDE.md — Afterglow

## Project overview

Afterglow turns the genuine warmth in a stream's chat into a shareable recap the
streamer receives after going offline. Real messages only, ranked by the
relationship behind them, on a page built to be screenshotted.

Full description, feature list, and rationale: **[PROJECT.md](PROJECT.md)**.
Read it before planning any feature — it records what was deliberately rejected
and why, which is as important as what's in scope.

**One-line scope:** ingest chat → detect stream end → one batched LLM call over
the full log → ranked recap → page + OG image + delivery.

**Who this is for, first:** one specific streamer who broadcasts **only on
Bmiss** — a mobile-only app with no public API and no web player. Afterglow is a
gift for her before it is a product. Twitch and YouTube stay in scope behind the
same `ChatSource` interface, but when the two goals conflict, the gift wins.

**The scheduling consequence:** Bmiss chat is capture-or-lose-it and exposes no
relationship metadata, so the only signals that matter (who returns, who is a
regular, who is new) accrue purely by observing the same handles across many
streams. **Capture ships before anything else, even crude.** Every stream that
goes by uncaptured is permanently lost data the recap can never recover.

### Stack

| Layer | Choice |
|---|---|
| Language | Go 1.26 |
| Database | Postgres |
| Frontend | Go `html/template`, server-rendered. No JS build step. |
| Bmiss capture | Kotlin Android accessibility service, run in an Android emulator on the M1 as an ordinary viewer |
| Deploy | Single Docker container, Fly.io, US-east |
| LLM | Claude (`claude-sonnet-5` for recap generation; see `/claude-api` skill before touching model IDs or pricing) |

### Hard boundaries — do not cross without an explicit decision

- **Never write to a stream's chat.** Not a message, not an emote, ever. Reading only.
- **Never generate, paraphrase, or embellish a viewer's words.** The model selects and ranks; it does not author. A recap containing an invented compliment is a product-destroying bug, not a cosmetic one.
- **Never surface hate to the streamer** — not even as a filtered/collapsed count.
- **No live overlay, no on-stream display.** Out of scope. See PROJECT.md §3.
  (The Bmiss capture app is an on-device *reader*, not a streamer-facing app —
  it is the exception that proves the rule.)
- **Nothing is installed on her phone and nothing about her account changes.**
  Capture runs on our machine, signed in as an ordinary viewer. The gift stays a
  surprise.
- **The recap page must stay screenshot-legible.** Distribution depends on it.

---

# Working rules

<!-- Copied verbatim from ~/.claude/skills/project-setup/references/rules.md.
     Standing rules across all projects. Project-specific additions follow below. -->


<!-- Edit this file once and every new project picks up the changes.
     It is copied verbatim into each project's CLAUDE.md by /project-setup. -->

## Workflow

- **Plan before coding.** Discuss and agree on the approach/architecture before writing any code. For non-trivial features, present a short plan and wait for approval.
- **Use subagents for big tasks.** Delegate research, implementation of independent pieces, and review to parallel agents (planner → implementer → reviewer for large features).
- **Small steps.** Small commits with clear messages; one logical change per commit.

## Code quality

- Keep it simple — no over-engineering, no speculative abstractions, no features that weren't asked for.
- Prefer boring, readable code over clever code.
- Tests are required for core logic; write them alongside the implementation, not after.
- Handle errors explicitly; no silent failures.

## Naming & patterns

- Names describe intent, not implementation (`getUserOrders`, not `fetchData2`).
- Follow the dominant pattern already in the codebase before introducing a new one; if a new pattern is needed, note why in the PR/commit.
- Consistent casing per language convention (camelCase in JS/TS, snake_case in Python, etc.).
- One responsibility per function/module; if a file needs a scroll-map, split it.

## Preferred stack defaults

<!-- Filled from actual usage, Aug 2026. Propose these first; only ask when the project doesn't fit. -->

Pick the row that matches what's being built:

| Building | Language | Stack |
|---|---|---|
| Protocol / telematics / backend server | **Go** | Postgres, NATS for the message bus, Docker |
| Android app | **Kotlin** | Jetpack Compose, single-activity, minimal dependencies |
| Device firmware | **C** | Vendor SDK (ASR / ThreadX RTOS), strict HAL / APP split |
| Tooling, flashers, factory-line utilities | **Python** | Packaged as a standalone Windows exe — line machines have no Python |
| Scripts, data, ML | **Python** | |

- **Database:** Postgres. SQLite only for local/embedded single-user cases.
- **Cloud:** AWS (IoT Core / MQTT is the familiar ground). **Any product serving India hosts in an India region — non-negotiable, data-privacy driven.**
- **Version control:** git, commit at every phase boundary.
- **Targets:** developed on an M1 Pro Mac; factory-floor tooling must run on Windows; Android work is verified on an emulator before shipping an APK.

## Tests

- Servers and apps (Go, Kotlin, Python): tests are required for core logic, written alongside the implementation.
- Device firmware: no test suite — validated on real hardware.

## Deliverables

- Every build ends with a runnable artifact in hand: release APK/AAB, release folder, or Windows exe — not just source.
- Architecture gets documented in both diagram and prose form, with back-of-envelope capacity numbers, before implementation starts.

---

# Project-specific rules

## Deviations from the standard rules (agreed, not accidental)

| Standard rule | What we're doing | Why |
|---|---|---|
| Cloud is AWS; anything serving India hosts in an India region | Fly.io, US-east | The India-region rule is a data-privacy rule about serving Indian users. This product serves Twitch/YouTube streamers, overwhelmingly US/EU, so it doesn't bind. US-east also sits near Twitch's IRC edges, which matters for long-lived connections. AWS setup time is not worth it at weekend scale. |
| NATS for the message bus | No message bus | One binary, in-process channels. A bus at 50 watched channels is speculative infrastructure. Revisit only if ingestion and recap generation need to scale apart. |
| Ship a runnable artifact (APK / exe / release folder) | Docker image + a live URL | The equivalent deliverable for a web service. Every phase still ends with something runnable. |

## Rules that come from this product specifically

- **Attribution is sacred.** Every quoted message must be traceable to a real
  message ID, author, and timestamp. If provenance can't be proven, it doesn't
  render. No exceptions, no "close enough".
- **The model selects; it never writes.** Recap copy around the messages can be
  templated. The messages themselves are passed through byte-for-byte.
- **Hostile-read test.** Before any message is eligible for quoting, ask whether
  it could be a crafted insult that passes a naive positivity filter. Assume
  adversarial input.
- **Privacy defaults tight.** Short retention on raw chat, viewer opt-out
  honoured everywhere, one-click yank on any quoted message.
- **Cost cap enforced in code, not in discipline.** A hard channel limit and a
  per-day recap budget, checked before work starts — not a number in a doc.
- **Cheap tests over live streams.** Core logic (ranking, session stitching,
  filtering) must be testable against recorded chat-log fixtures with no
  network. Never write a test that needs a live stream.

# Architecture

```
   Bmiss (no API)      ┌──────────────────────────────┐
   Android emulator    │  ChatSource (interface)      │
   + accessibility ───▶├──────────────────────────────┤
   service → JSONL     │ bmiss/   ingest captured     │
                       │          JSONL, dedupe       │
        Twitch IRC ───▶│ twitch/  persistent socket,  │
        (live only)    │          goroutine/channel   │
                       │                              │
       YouTube API ───▶│ youtube/ commentThreads.list │
       (VOD)           │          API key, polled     │
                       └───────────────┬──────────────┘
                                 │ normalised Message
                                 ▼
                 ┌──────────────────────────────┐
                 │  store/   Postgres           │
                 │  raw chat, short retention   │
                 └───────────────┬──────────────┘
                                 │ stream-end trigger
                                 ▼
                 ┌──────────────────────────────┐
                 │  recap/                      │
                 │  1. prefilter (spam, dupes)  │
                 │  2. relationship scoring     │
                 │  3. ONE batched LLM call     │
                 │  4. hostile-read check       │
                 └───────────────┬──────────────┘
                                 ▼
                 ┌──────────────────────────────┐
                 │  web/  /r/{plat}/{chan}/{d}  │
                 │        + OG image render     │
                 │        + email delivery      │
                 └──────────────────────────────┘
```

**In prose:** a source-agnostic ingester normalises Twitch IRC messages and
YouTube VOD comments into one `Message` shape and writes them to Postgres. When
a stream is detected as ended (Twitch) or a VOD has aged ~24h (YouTube), the
recap pipeline prefilters the log down to plausible candidates, scores each
author by relationship weight, sends the surviving set to the model in a single
request for selection and ordering, runs a hostile-read pass over anything
chosen, and renders a static page plus a social preview image.

Ranking runs *before* the model, not after. The model's job is judgement over a
pre-scored candidate set, not sorting ten thousand raw lines.

## Capacity, back of envelope

MVP cap: **50 watched channels.**

| | Number |
|---|---|
| Messages, busy 3.5h stream | ~10k (≈50/min) |
| Worst case across 50 channels | ~500k messages/day |
| Storage at ~200 B/message | ~100 MB/day, ~700 MB at 7-day retention |
| Goroutines | 1 per channel + pool — negligible |
| Recaps/day | ≤50 |

**The one number that bites:** 10k raw messages is roughly 150k tokens, which is
uncomfortably close to a single-request ceiling. The prefilter stage is
therefore load-bearing, not an optimisation — dedupe, emote-only spam, and
sub-threshold authors have to come out before the model sees anything. Target
≤50k tokens per recap. For model IDs, context limits and current pricing,
consult the `/claude-api` skill rather than assuming.

Postgres at this volume is unremarkable. Nothing here needs sharding, queues, or
a cache. If a design starts to need those at 50 channels, the design is wrong.

## Repo layout

```
cmd/afterglow/      entrypoint
capture/            Kotlin Android accessibility-service app (separate module)
internal/
  ingest/           ChatSource interface + bmiss/, twitch/, youtube/
  recap/            prefilter, scoring, LLM call, hostile-read
  store/            Postgres access
  web/              handlers, templates, OG image
web/templates/      html/template files
testdata/           recorded chat logs — fixtures for offline tests
```

Packages get created when they're first implemented, not up front.
