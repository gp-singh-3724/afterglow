# Afterglow

Streamers remember the one person who told them to quit, and forget the forty
who said something kind — because hate arrives as a spike and love arrives as a
drizzle that scrolls away in four seconds. Afterglow reads a stream's chat,
and after the stream ends it hands the streamer a page of the genuinely warm
things people actually said, ranked by the relationship behind them: the mod of
two years outranks fifty strangers saying "nice play". Every word is real,
attributed, and passed through untouched. Nothing is generated, nothing is
posted into chat, nothing appears on stream.

Built first as a gift for one person who streams only on Bmiss — a mobile-only
app with no public API. Twitch and YouTube are kept in scope for where it could
go afterwards.

Start here: **[POC.md](POC.md)** — the weekend proof of concept, which needs no
capture code at all.

Full description and feature list: [PROJECT.md](PROJECT.md).
Working rules and architecture: [CLAUDE.md](CLAUDE.md).
What to build next: [TASKS.md](TASKS.md).

## Stack

Go 1.26 · Postgres · `html/template`, server-rendered · Docker · Fly.io (US-east)

## Running the POC

One command builds a real recap page from recorded fixtures, end to end, with no
network and no API key.

```sh
createdb afterglow_demo
go build -o /tmp/afterglow ./cmd/afterglow

export DATABASE_URL="postgres://localhost:5432/afterglow_demo?sslmode=disable"
/tmp/afterglow demo          # seed, generate, publish, print the URL
/tmp/afterglow serve &       # http://localhost:8080

curl -s localhost:8080/healthz
curl -s localhost:8080/r/bmiss/anaya/$(date +%F)
```

`demo` prints the exact URL, which carries the date the recap was generated.

### What `demo` actually does

1. Runs the migrations.
2. Seeds the channel `bmiss/anaya` with the 39 prior streams behind
   `testdata/llm/history.json`. Those seeded streams contain **join rows only** —
   a handle and a timestamp, no chat text. Nothing invents a viewer's words, not
   even in a seeder.
3. Ingests `testdata/llm/session-recap.jsonl` through the real parser and the
   real store: 94 rows, 18 handles, deduped on the contract's message key.
4. Runs the recap pipeline — prefilter, relationship ranking, one batched
   selection call, an independent hostile-read pass, provenance verification —
   and stores the result.
5. Approves it. Recaps are created `pending` and unreachable at their URL until
   a human approves; `demo` passes `--approve` and logs a WARN saying so.

Re-running it inserts nothing and regenerates nothing: a published recap is
never rewritten.

### Selection is a recorded fixture unless you set an API key

**With `ANTHROPIC_API_KEY` unset — the default here — selection and the hostile
read are replayed from `testdata/llm/` and `testdata/hostile/`. No model is
called.** Set `ANTHROPIC_API_KEY` and the same code paths run against
`claude-sonnet-5` instead. Which one is active is logged at startup and again
beside every generated recap, as `live_model=true|false`, so nobody is ever left
guessing where a page came from.

The recorded responses are keyed by the SHA-256 of the candidate set they were
recorded against, so a prefilter change makes them **miss loudly** rather than
quietly validate a new candidate set against an old answer. `demo` pins
`MIN_AUTHOR_MESSAGES=1` for that reason; the deployment default is 2.

### Bmiss capture is not part of this

Nothing here captures anything. There is no emulator, no accessibility service
and no Android module yet — capture is blocked on reconnaissance of the Bmiss
app (see `capture/host/CONTRACT.md`, whose package name, room ids and resource
ids are still placeholders). Everything above runs against JSONL fixtures that
were written to that contract by hand.

### Other subcommands

```sh
afterglow serve                 # migrations, then the HTTP server (the default)
afterglow ingest --dir DIR      # parse capture JSONL, resolve sessions, insert idempotently
afterglow recap --session ID    # run the recap pipeline for one session
afterglow seed                  # load the demo corpus only
afterglow demo                  # seed, recap, print the URL
```

Configuration is environment only: `DATABASE_URL` (required), `PORT` (8080),
`MAX_WATCHED_CHANNELS` (50), `MAX_RECAPS_PER_DAY` (50), `MIN_AUTHOR_MESSAGES`
(2), `AFTERGLOW_TESTDATA_DIR` (`testdata`), `ANTHROPIC_API_KEY` (unset),
`AFTERGLOW_ADMIN_TOKEN` (unset). Both caps are checked in code before any work
starts; a malformed value stops the process rather than falling back to the
default.

`AFTERGLOW_ADMIN_TOKEN` gates `POST /admin/recaps/{id}/approve` and
`POST /admin/quotes/{id}/yank`. **Without it those two routes are not registered
at all** and `serve` logs `admin routes enabled=false`. With it, they require
`Authorization: Bearer <token>` and 404 on anything else. Approve is the only
thing in the product that publishes a page, so it is not a URL a stranger may
POST to.

`serve` also runs the idle-session sweep every five minutes and the retention
prune hourly. The prune is why a freshly seeded demo logs
`pruned expired rows` — the seeded join rows are years past the seven-day raw-chat
window, while the presence rows they produced live on their own 365-day clock.
That split is the point: "here for 38 of your last 40" has to survive a prune of
what was said.

## Tests

```sh
go test ./...   # runs against recorded fixtures in testdata/ — no network, no live stream
```

Store tests need a Postgres and are skipped without one, so the command above
stays green on a machine that has none:

```sh
brew services start postgresql@16
createdb afterglow_test
AFTERGLOW_TEST_DATABASE_URL="postgres://localhost:5432/afterglow_test?sslmode=disable" go test ./...
```

Each store test gets its own schema and drops it afterwards, so they can run in
parallel against one database and leave nothing behind.

## Status

The pipeline runs end to end offline: ingest → store → prefilter → ranking →
selection → hostile read → page. `afterglow demo` produces a real, screenshot-
legible recap whose every quote traces to a message row.

Not done: Bmiss capture (blocked on reconnaissance), Twitch and YouTube sources,
the OG image, and email delivery.
The next move is still not in this repo — it is hand-collecting real comments
from her streams (task 1). See [POC.md](POC.md).

Outreach to the Bmiss team is drafted in
[outreach/bmiss-proposal.md](outreach/bmiss-proposal.md) — send it only once the
POC recap exists to attach.
