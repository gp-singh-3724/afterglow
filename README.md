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

## Setup

```sh
# requires Go 1.26+ and a local Postgres
cp .env.example .env      # fill in TWITCH_*, YOUTUBE_API_KEY, ANTHROPIC_API_KEY, DATABASE_URL
go mod download
go run ./cmd/afterglow
```

## Tests

```sh
go test ./...   # runs entirely against recorded fixtures in testdata/ — no network, no live stream
```

## Status

Pre-POC. No code beyond the entrypoint. The next move is not in this repo — it
is hand-collecting ~400 real comments from three of her streams (task 1) and
building a throwaway script that turns them into one page. See [POC.md](POC.md).

Outreach to the Bmiss team is drafted in
[outreach/bmiss-proposal.md](outreach/bmiss-proposal.md) — send it only once the
POC recap exists to attach.
