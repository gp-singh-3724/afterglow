# Afterglow

Streamers remember the one person who told them to quit, and forget the forty
who said something kind — because hate arrives as a spike and love arrives as a
drizzle that scrolls away in four seconds. Afterglow reads a stream's chat,
and after the stream ends it hands the streamer a page of the genuinely warm
things people actually said, ranked by the relationship behind them: the mod of
two years outranks fifty strangers saying "nice play". Every word is real,
attributed, and passed through untouched. Nothing is generated, nothing is
posted into chat, nothing appears on stream.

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

Pre-MVP. Nothing ingests yet. Start at task 1 in [TASKS.md](TASKS.md).
