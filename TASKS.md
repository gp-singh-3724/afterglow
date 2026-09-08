# Afterglow — tasks

Ordered. Each ends with something runnable and a commit.
Per CLAUDE.md: plan before coding; planner → implementer → reviewer for anything
non-trivial (tasks 3, 5, 6, 7 deserve the full flow).

**Read this first.** Two facts drive the whole order below.

1. **The emotional payoff is the only real unknown.** Capture is tedious but
   solvable; whether a recap actually moves her is not knowable in advance. So
   the POC comes first and needs no capture code at all — see `POC.md`.
2. **Bmiss chat is capture-or-lose-it and exposes no relationship metadata.**
   Who is a regular, who returned, who is new can only be derived by watching
   the same handles across many streams. Comments do persist in-session (30+
   minutes of scrollback confirmed), so capture is scroll-and-dump near the end
   of a stream rather than a continuous listener — but a stream nobody watched
   is still gone forever.

## First — the POC (see POC.md)

Answers the only question that can kill this: does a recap actually land? Needs
no capture code, no database, no server. One weekend, thrown away afterwards.

- [x] 0. Project setup — CLAUDE.md, PROJECT.md, agents, scaffold, `go build` green
- [ ] 1. **Hand-collect ~400–500 comments** from **three** of her past streams into one CSV/JSONL (`stream_id, handle, text, timestamp`). Typed, transcribed from screenshots, whatever works — manual is the point. Three streams, because cross-stream repetition is what makes the relationship signal real.
- [ ] 2. **One-shot recap script.** Scoring → prefilter → single LLM call → one self-contained HTML file. A single Python file is the right tool. **Do not build this inside the Go architecture** — throwing it away is the plan.
- [ ] 3. **Read every selected quote yourself** before she sees it. Real, unaltered, correctly attributed, and survives a hostile read. Manual review is correct at this scale.
- [ ] 4. **Show her.** Success is her face, not a metric. If she says "that's nice" and puts the phone down, stop — that is a real answer and more engineering will not change it.
- [ ] 5. **Email Bmiss** (`outreach/bmiss-proposal.md`) with the rendered recap attached. Not before it exists — the artifact is the whole pitch. Then carry on; this route blocks nothing.

## Then — capture, if the POC landed

- [ ] 6. **Crude capture.** Android Studio emulator on the M1 (ARM64, runs Bmiss natively), signed in as an ordinary viewer. Scroll the chat to the top near the end of the stream and dump the buffer — **scroll-and-dump, not a continuous listener**. Self-healing: if it fails you re-scroll and recover. Nothing on her phone, nothing changed on her account.

## The capture, properly

- [ ] 7. **Kotlin accessibility service.** Reads the Bmiss chat view's text nodes directly — real text, real handles, no OCR mangling, no protocol reversing. Writes JSONL. Sideloaded to the emulator only; this can never go on Play Store (accessibility permissions are heavily restricted), and that is fine — it is not a published app.
- [ ] 8. **Postgres schema + store.** `messages`, `channels`, `sessions`, `recaps`, `optouts`, retention column from day one. Ingest the JSONL from task 7 through a `bmiss` ChatSource. Tests against fixtures in `testdata/`.
- [ ] 9. **Derived relationship signals** — the Bmiss-specific replacement for follow age and mod status. Per handle: streams seen in, total messages, first seen, last seen, longest gap, returned-after-gap, first-time speaker. **This is the whole ranking input on Bmiss and it only gets good with weeks of captured data.** Pure logic over stored rows — test it hard, offline.

## The recap

- [ ] 10. **Prefilter.** Dedupe copypasta, drop emote-only spam and sub-threshold handles. Load-bearing for cost — target ≤50k tokens surviving into the LLM call. Fixture-driven tests with hand-labelled expectations.
- [ ] 11. **Recap generation.** One batched call over the survivors. Model selects and orders; it never authors. Provenance preserved end to end. Hostile-read pass over everything selected. Check the `/claude-api` skill for current model id and pricing.
- [ ] 12. **The page.** Server-rendered, screenshot-legible as the acceptance criterion. Message of the night, the wall, peak moment, who came back, new voices, streaks.
- [ ] 13. **Give it to her.** For a gift the delivery is not an automated email — decide the moment and the form (a link, a printed copy, both). Ship this before any of the product work below.

## After the gift — the product half

- [ ] 14. Twitch IRC ingest + Helix session detection, behind the same `ChatSource`
- [ ] 15. YouTube VOD comments (`commentThreads.list`, API key only)
- [ ] 16. OG image generation, so shared links unfurl with content visible
- [ ] 17. Cold recaps for any public YouTube channel — no signup, the demo is their own data
- [ ] 18. Privacy controls: opt-out registry at render time, one-click yank, public/unlisted per recap
- [ ] 19. Deploy — Dockerfile, Fly.io US-east, managed Postgres, retention prune job
- [ ] 20. Ship to ~10 streamers, watch whether anyone posts theirs

## Watch out for

1. **Building the pipeline before the POC.** The failure mode with the highest cost: weeks of capture engineering for a recap that turns out not to move her. POC.md exists to prevent exactly this.
2. **Uncaptured streams are gone forever.** Relationship signals accrue only with time, so once the POC lands, capture starts immediately and stays running.
3. **Bmiss has no relationship API at all.** Everything §4 of PROJECT.md depends on has to be inferred from observation. On Twitch this is a lookup; here it is weeks of patience.
4. **The central product risk is that it doesn't help.** A wall of praise may slide off someone in a bad headspace — people who are fragile discount praise and internalise criticism regardless of presentation. For a gift this matters less; you'll see her face. That is better evidence than any metric.
5. **Sarcasm and affectionate trash talk.** "get destroyed lmao" from a regular is love; "wow you're SO good at this" quoted large is a crafted humiliation that passes every naive filter.
6. **The app will update and break capture.** Accessibility node structure is not an API and has no stability guarantee. Expect to re-fix it.
7. **Cert pinning** blocks the mitmproxy fallback against Tencent/Alibaba-hosted infrastructure. Don't start down that path casually — it is weeks, not a weekend.
8. **Republishing viewers' words.** Even for a private gift, the people quoted never agreed to it. Keep the page unlisted, honour a yank request, prune raw logs.
9. **Token ceiling.** ~10k messages ≈ 150k tokens. Measure tokens per recap from the first run.
10. **Thin chat, thin recap.** A small Bmiss stream may not produce enough material for a good recap from one night — which is another argument for capturing across many streams and letting the gift cover a season, not an evening.
