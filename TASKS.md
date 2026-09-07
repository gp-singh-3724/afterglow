# Afterglow — MVP tasks

Ordered. Each task ends with something runnable and a commit.
Per CLAUDE.md: plan before coding, and use planner → implementer → reviewer for
anything non-trivial. Tasks 3, 4 and 6 are the ones that deserve the full flow.

## Weekend 1 — prove the recap is worth reading

- [x] 0. Project setup — CLAUDE.md, PROJECT.md, agents, scaffold, `go build` green
- [ ] 1. **Postgres schema + store package.** `messages`, `channels`, `sessions`, `recaps`, `optouts`. Retention column from day one — don't retrofit it. Migrations, and a `store` package with tests against a throwaway DB.
- [ ] 2. **Twitch IRC ingest.** Anonymous connection, one goroutine per channel, reconnect with backoff, write normalised `Message` rows. Enforce `MAX_WATCHED_CHANNELS` before a connection is opened. Test against a recorded IRC transcript in `testdata/`.
- [ ] 3. **Session detection + stitching.** Poll Helix stream status; open a session on live, close it after the channel has been offline past a grace window. Reconnects and short restarts stitch into one session — two half-recaps for one stream is a bug users will notice immediately. *Pure logic over timestamps: test it hard, offline.*
- [ ] 4. **Prefilter + relationship scoring.** Dedupe copypasta, drop emote-only spam and sub-threshold authors, then score each author: follow age, sub tenure, mod/VIP, streams attended, returning-after-gap, first-time speaker. **Load-bearing for cost** — target ≤50k tokens surviving into the LLM call. Fixture-driven tests with hand-labelled expectations.
- [ ] 5. **Recap generation.** One batched call over the surviving candidates. Model selects and orders; it never authors. Provenance (message id, author, timestamp) preserved end to end. Hostile-read pass over everything selected before it can render. Check `/claude-api` skill for the current model id and pricing.
- [ ] 6. **The recap page.** `/r/{platform}/{channel}/{date}`, server-rendered, public. **Screenshot-legible is the acceptance criterion** — if it doesn't read well as a cropped phone screenshot, it isn't done. Message of the night, the wall, peak moment, who came back, new voices, streaks, the three stats worth showing.
- [ ] 7. **OG image generation.** Render the top of the recap to a PNG so links unfurl with content visible in Discord and Twitter. Cache per recap.
- [ ] 8. **Email delivery** on session close, with the link.
- [ ] 9. **Deploy.** Dockerfile, Fly.io US-east, managed Postgres, retention prune job on a schedule.

## Weekend 2 — the growth half

- [ ] 10. **YouTube VOD comment ingest.** `commentThreads.list`, API key only, no OAuth. Feeds the same pipeline through the `ChatSource` interface.
- [ ] 11. **Cold recaps.** Generate for any public YouTube channel with no signup, so a streamer's first look at the product is their own data. Then a claim flow.
- [ ] 12. **Privacy controls.** Viewer opt-out registry honoured at render time, one-click yank on a quoted message, public/unlisted toggle per recap.
- [ ] 13. **Download-as-image** button on the page.
- [ ] 14. Ship to ~10 streamers and watch whether anyone posts theirs.

## Watch out for

1. **The central risk is that it doesn't help.** A wall of praise may slide right off someone already in a bad headspace — people who are fragile discount praise and internalise criticism regardless of presentation. This may work best for the people who need it least. Shipping is the only way to find out; do not build weekend 2 before task 14 answers it.
2. **Sarcasm and affectionate trash talk.** "get destroyed lmao" from a regular is love; "wow you're SO good at this game" quoted in large type is a crafted humiliation that passes every naive filter. Assume adversarial input.
3. **Twitch chat is capture-or-lose-it.** Miss the live window and the data is gone forever. Ingest reliability is not a polish item.
4. **The token ceiling is real.** ~10k messages ≈ 150k tokens. If the prefilter underperforms, recap cost and latency both blow up. Measure tokens per recap from the first run.
5. **Republishing viewers' words** on a permanent public page is a new context they never consented to. Retention, opt-out and yank ship with the feature, not after it.
6. **Uncapped unit costs.** Per-channel ingestion plus per-recap LLM calls mean a good week becomes a bill. The caps live in code and are checked before work starts.
7. **Thin chat, thin recap.** Small streamers are the target and have the least material. Find the floor below which a recap is sad rather than warming, and don't send one below it.
8. **Session-end flakiness.** Drops, restarts and split streams are the most likely source of embarrassing bugs in the MVP.
