# Afterglow

> The warmth a stream leaves behind, after the stream is over.

*(Working name. "Cheer" was rejected — on Twitch it already means donating Bits.)*

---

## 1. The problem

Streamers quit. Harassment and burnout are among the most-cited reasons, and the
mechanism is a specific, well-documented asymmetry:

- **Hate arrives as a spike.** A raid, a pile-on, five messages in ten seconds.
  It lands as a wave and it is emotionally sticky.
- **Love arrives as a drizzle.** One warm message every few minutes, visible for
  four seconds before chat scrolls it into the void.

Same total volume. Completely different felt intensity. At 2am after going
offline, the streamer remembers the one person who said "quit, you're trash" and
not the forty who said something kind, because the forty were never given any
weight.

Afterglow does not manufacture positivity. It rescues the positivity that
already happened and gives it the weight the raw chat stream denied it.

## 2. What it is

After a stream ends, the streamer gets a recap page: the genuinely warm things
their chat said, who said them, and when the room peaked. Every word is real and
attributable. Nothing is generated, nothing is posted into their chat, nothing
is displayed on stream.

**The page is designed to be screenshotted.** That is a hard design constraint,
not a nice-to-have — a shared recap is the entire distribution model.

## 3. What it is explicitly NOT

Recording these because each one was considered and rejected for a reason:

| Not this | Why not |
|---|---|
| A bot that posts encouraging comments into chat | Fake praise has zero emotional value the moment it's known to be fake, and automated chat inflation is a bannable TOS violation on both platforms. |
| A live on-stream overlay | Streamers' attention is already maxed out mid-stream. Also: anything pinned live is a target for crafted, filter-passing insults. Revisit only after the recap proves itself. |
| A moderation / anti-harassment tool | Crowded space, entrenched free incumbents (AutoMod, Shield Mode, Nightbot, StreamElements). We surface the good; we don't fight the bad. |
| A sentiment dashboard with charts | Nobody screenshots a chart of their feelings. |
| A mobile app | The recap is a link. Links work everywhere. |

## 4. The insight the product is built on

**Rank by relationship, not by sentiment score.**

The obvious ranking is "how positive is this message." It is the wrong one.
"Nice play!" from a stranger and "I've watched you every week for two years,
don't stop" from a long-time mod score nearly the same on any sentiment model
and land in completely different universes.

The signal that matters is *who is saying it and what they've invested*:

- how long they've followed
- subscriber tenure, mod / VIP status
- how many of this streamer's streams they've turned up to
- whether they've just come back after a long gap
- whether they've never spoken before and chose tonight to say something

That data is available from both platforms' APIs and, as far as we can tell,
nobody is using it for this. It is the defensible part of the product.

## 5. Sources — two very different shapes

| | Twitch | YouTube |
|---|---|---|
| Data | Live IRC chat | VOD comment section |
| Auth | Anonymous read, no OAuth | **API key only, no OAuth** |
| Cost | Free | ~1 quota unit / call, 100 comments per call, 10k units/day default |
| Capture | **Must be connected live** — miss it and it's gone forever | Fetch any time after publish |
| Timing | Recap fires at stream end | Recap ~24h later as comments accumulate |
| Signup needed? | Yes (must register the channel to watch it) | **No — any public channel** |

YouTube *live chat* (`liveChatMessages.list`) is deliberately out of scope: it
needs per-streamer OAuth, is polled, is quota-hungry, and is not reliably
retrievable once the stream ends. VOD comments are the better source anyway —
someone who writes a comment after watching is more considered than someone
firing a message into a fast live chat.

### The consequence that matters most

Because public YouTube comments need only an API key, **we can generate a real
recap for any public channel before that streamer has ever heard of us.** The
demo is their own data. No onboarding, no signup, no empty state. That is a
cold-start unlock the Twitch side structurally cannot match, and it should shape
the growth plan.

## 6. Features

### 6.1 MVP — the thing that has to exist

- **Twitch ingest** — anonymous IRC, one goroutine per watched channel, capped allowlist
- **YouTube ingest** — `commentThreads.list` against a video ID, API key only
- **Stream-end detection** — Helix stream status; stitch reconnects/restarts within a window into one session rather than emitting two half recaps
- **Batched recap generation** — on stream end, hand the *entire* log to one LLM call. No per-message classification: context is what makes sarcasm and in-jokes legible, and a 3-hour stream fits comfortably in one request for cents
- **Relationship-weighted ranking** — the §4 signals, scored server-side before the model sees anything
- **The recap page** — `/r/{platform}/{channel}/{date}`, public, screenshot-optimised
- **Auto-generated OG image** — so the link unfurls with the content visible in Discord and Twitter, not as a bare URL
- **Email delivery** at stream end

### 6.2 Recap contents

- **Message of the night** — one message, given the whole top of the page
- **The wall** — 5–8 more, each with who said it and their standing ("mod, 2 years", "back after 4 months")
- **Peak moment** — where message rate spiked, with a deep link to that timestamp in the VOD
- **The turn** — where chat went quiet and then erupted; usually the best moment of the stream
- **Who came back** — viewers returning after a gap, called out by name
- **New voices** — first-time chatters who said something real
- **Streaks** — "kai has been at 47 of your last 50"
- **Stats, but only the ones that mean something** — unique chatters, duration, and *returning* viewers vs last stream. Not raw view count; that number is already everywhere and makes people feel worse.

### 6.3 Safety and filtering

- **Hate is excluded, never surfaced.** The streamer does not see a "here's what was filtered" section. That would defeat the entire purpose.
- **Backhanded-compliment guard.** Assume adversarial input from day one. "wow you're SO good at this game" passes a naive sentiment filter and is devastating when quoted in large type. Anything quoted must survive a hostile read.
- **Copypasta and spam dedupe** — forty identical hype emotes are not forty compliments.
- **Emote-aware parsing** — on Twitch the emote often *is* the sentiment.
- **Affectionate trash talk** — "get destroyed lmao" from a regular is love. This is why ranking runs before the model and why per-channel calibration matters.
- **Per-channel calibration** — learn what warmth looks like in *this* room, because it differs wildly between a chess channel and a Rust channel.

### 6.4 Privacy — a first-class concern, not a footnote

We take viewers' words and republish them, attributed, on a permanent public
page. Chat is technically public, but a permanent quotable page is a *new
context*, and the people quoted never agreed to it.

- Short retention on raw chat logs; prune aggressively on a schedule
- Viewer opt-out registry — never quote this handle again, anywhere
- Per-recap visibility: public / unlisted, streamer's choice
- One-click yank on any quoted message, no questions asked
- Store only what the recap needs after generation; the raw log is not the product

### 6.5 Growth

- **Cold recaps** — generate for any public YouTube channel, then show the streamer their own
- **Claim flow** — "this is your channel, take it over"
- **Download-as-image** button, because the screenshot is happening anyway
- **Footer attribution** on shared recaps

### 6.6 Later — only after the recap earns it

- Discord bot posting the recap into the streamer's own server
- Weekly / monthly roll-up ("your month in warmth")
- The live overlay, if and only if streamers ask for it unprompted
- Kick, Rumble, and other platforms

## 7. The economics, stated honestly

This is a weekend side project, not a business plan. That is a deliberate
framing and the design follows from it:

- Streamers are famously poor customers. Nearly every tool in this market is
  free; the one model that reliably makes money is taking a cut of donations,
  which is a payments business, not this.
- Both platforms could ship a version of this themselves.
- Therefore: **success here means it spreads, not that it sells.** Every design
  decision that trades polish for shareability is the right trade.

**Cost discipline is non-negotiable.** Per-channel ingestion and per-recap LLM
calls mean a good week turns into a bill. Hard cap on watched channels from day
one, waitlist beyond it. Side projects with uncapped unit costs are how people
end up resenting their own success.

## 8. How we'll know it worked

Ship to ~10 streamers.

- **Working:** two or more post their recap publicly, unprompted.
- **Not working:** they read it, say "nice", never mention it again.

The second outcome is a pleasant tool nobody needed. Close it out and lose
nothing but a weekend. Do not iterate on a product nobody shares — sharing *is*
the metric, because it's the only distribution this thing will ever have.

## 9. Open questions

- Does a wall of praise actually help someone in a bad headspace, or does it
  slide off? People who are already fragile discount praise and internalise
  criticism regardless of presentation. The recap may work best for people who
  need it least. **This is the central product risk and shipping is the only way
  to find out.**
- Thin chat means a thin recap — and small streamers are exactly who this is
  aimed at. Is there a floor below which the recap is sad rather than warming?
- Is a streamer's *first* recap the best one they'll ever get, with every
  subsequent one feeling flatter?
