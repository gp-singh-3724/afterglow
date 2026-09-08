# Afterglow — tasks

Ordered. Each ends with something runnable and a commit.
Per CLAUDE.md: plan before coding; planner → implementer → reviewer for anything
non-trivial (tasks 3, 5, 6, 7 deserve the full flow).

**Read this first:** Bmiss chat is capture-or-lose-it, and Bmiss exposes no
relationship metadata — who is a regular, who returned, who is new can *only* be
derived by watching the same handles across many streams. Every stream that goes
by uncaptured is data the recap can never recover. So capture ships first, ugly,
before anything else is designed.

## Now — start the clock

- [x] 0. Project setup — CLAUDE.md, PROJECT.md, agents, scaffold, `go build` green
- [ ] 1. **Crude capture, tonight.** Android Studio emulator on the M1 (ARM64 image, runs Bmiss natively), signed in as an ordinary viewer of her stream. Get *anything* that writes `{handle, text, timestamp}` to a JSONL file — manual `uiautomator dump` on a loop is acceptable at this stage. Ugly and running beats clean and next week. **Nothing installed on her phone, nothing changed on her account.**
- [ ] 2. **Data-portability request** (parallel, free, no code). She emails `contact@bmiss.com` citing the portability clause in their privacy policy; HK PDPO backs the access right. May be ignored, may take weeks, may return better data than any capture. Only do this if tipping her off is acceptable — it costs the surprise.

## The capture, properly

- [ ] 3. **Kotlin accessibility service.** Reads the Bmiss chat view's text nodes directly — real text, real handles, no OCR mangling, no protocol reversing. Writes JSONL. Sideloaded to the emulator only; this can never go on Play Store (accessibility permissions are heavily restricted), and that is fine — it is not a published app.
- [ ] 4. **Postgres schema + store.** `messages`, `channels`, `sessions`, `recaps`, `optouts`, retention column from day one. Ingest the JSONL from task 3 through a `bmiss` ChatSource. Tests against fixtures in `testdata/`.
- [ ] 5. **Derived relationship signals** — the Bmiss-specific replacement for follow age and mod status. Per handle: streams seen in, total messages, first seen, last seen, longest gap, returned-after-gap, first-time speaker. **This is the whole ranking input on Bmiss and it only gets good with weeks of captured data.** Pure logic over stored rows — test it hard, offline.

## The recap

- [ ] 6. **Prefilter.** Dedupe copypasta, drop emote-only spam and sub-threshold handles. Load-bearing for cost — target ≤50k tokens surviving into the LLM call. Fixture-driven tests with hand-labelled expectations.
- [ ] 7. **Recap generation.** One batched call over the survivors. Model selects and orders; it never authors. Provenance preserved end to end. Hostile-read pass over everything selected. Check the `/claude-api` skill for current model id and pricing.
- [ ] 8. **The page.** Server-rendered, screenshot-legible as the acceptance criterion. Message of the night, the wall, peak moment, who came back, new voices, streaks.
- [ ] 9. **Give it to her.** For a gift the delivery is not an automated email — decide the moment and the form (a link, a printed copy, both). Ship this before any of the product work below.

## After the gift — the product half

- [ ] 10. Twitch IRC ingest + Helix session detection, behind the same `ChatSource`
- [ ] 11. YouTube VOD comments (`commentThreads.list`, API key only)
- [ ] 12. OG image generation, so shared links unfurl with content visible
- [ ] 13. Cold recaps for any public YouTube channel — no signup, the demo is their own data
- [ ] 14. Privacy controls: opt-out registry at render time, one-click yank, public/unlisted per recap
- [ ] 15. Deploy — Dockerfile, Fly.io US-east, managed Postgres, retention prune job
- [ ] 16. Ship to ~10 streamers, watch whether anyone posts theirs

## Watch out for

1. **Uncaptured streams are gone forever.** The single biggest risk on this project and the reason task 1 has no dependencies. Relationship signals accrue only with time.
2. **Bmiss has no relationship API at all.** Everything §4 of PROJECT.md depends on has to be inferred from observation. On Twitch this is a lookup; here it is weeks of patience.
3. **The central product risk is that it doesn't help.** A wall of praise may slide off someone in a bad headspace — people who are fragile discount praise and internalise criticism regardless of presentation. For a gift this matters less; you'll see her face. That is better evidence than any metric.
4. **Sarcasm and affectionate trash talk.** "get destroyed lmao" from a regular is love; "wow you're SO good at this" quoted large is a crafted humiliation that passes every naive filter.
5. **The app will update and break capture.** Accessibility node structure is not an API and has no stability guarantee. Expect to re-fix it.
6. **Cert pinning** blocks the mitmproxy fallback against Tencent/Alibaba-hosted infrastructure. Don't start down that path casually — it is weeks, not a weekend.
7. **Republishing viewers' words.** Even for a private gift, the people quoted never agreed to it. Keep the page unlisted, honour a yank request, prune raw logs.
8. **Token ceiling.** ~10k messages ≈ 150k tokens. Measure tokens per recap from the first run.
9. **Thin chat, thin recap.** A small Bmiss stream may not produce enough material for a good recap from one night — which is another argument for capturing across many streams and letting the gift cover a season, not an evening.
