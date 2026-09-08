package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// channelCapLockKey serialises the watched-channel cap check with the insert
// that follows it. Distinct from advisoryLockKey so that a rolling deploy
// running migrations never blocks a channel being created, and vice versa.
const channelCapLockKey int64 = 0x4166746572676C63 // "Aftergl c"

// Channel is one watched channel, mirroring the channels table.
//
// SessionGap is a Go duration rather than the raw INTERVAL because it is only
// ever handed to ingest.ContinuesSession, which takes one.
type Channel struct {
	ID                int64
	Platform          string
	PlatformChannelID string
	DisplayName       string
	Slug              string
	Timezone          string
	Watched           bool

	SessionGap            time.Duration
	RetentionDays         int
	PresenceRetentionDays int

	// PrefilterConfig is the channel's calibration, raw as stored. The recap
	// package parses it; this package only carries it, because what warmth
	// looks like in a room is not a database question. An empty document is
	// "{}" and means the defaults.
	PrefilterConfig json.RawMessage
}

// scanner is whatever pgx hands back from QueryRow or Rows. Both satisfy it, so
// one scan helper serves single-row and multi-row queries.
type scanner interface {
	Scan(dest ...any) error
}

// channelColumns is the select list every channel read shares, so the column
// order and the scan order cannot drift apart.
//
// session_gap comes back as microseconds rather than as an INTERVAL: pgx has no
// scan plan from interval to time.Duration, and months and days are not fixed
// lengths anyway. A gap is always minutes or hours, so seconds-since-epoch of
// the interval is exact.
const channelColumns = `
	id, platform, platform_channel_id, display_name, slug, timezone, watched,
	(EXTRACT(EPOCH FROM session_gap) * 1000000)::bigint,
	retention_days, presence_retention_days, prefilter_config`

func scanChannel(s scanner) (Channel, error) {
	var c Channel
	var gapMicros int64
	var prefilterConfig []byte
	err := s.Scan(&c.ID, &c.Platform, &c.PlatformChannelID, &c.DisplayName, &c.Slug,
		&c.Timezone, &c.Watched, &gapMicros, &c.RetentionDays, &c.PresenceRetentionDays,
		&prefilterConfig)
	if err != nil {
		return Channel{}, err
	}
	c.SessionGap = time.Duration(gapMicros) * time.Microsecond
	c.PrefilterConfig = json.RawMessage(prefilterConfig)
	return c, nil
}

// withDefaults fills the zero values the schema has defaults for.
//
// A zero RetentionDays would fail the table's CHECK rather than mean "the
// default", so the Go zero value is mapped onto the same defaults the DDL
// declares. The two lists must stay in step with 0001_init.sql.
func (c Channel) withDefaults() Channel {
	if c.Timezone == "" {
		c.Timezone = "UTC"
	}
	if c.SessionGap == 0 {
		c.SessionGap = 45 * time.Minute
	}
	if c.RetentionDays == 0 {
		c.RetentionDays = 7
	}
	if c.PresenceRetentionDays == 0 {
		c.PresenceRetentionDays = 365
	}
	if len(c.PrefilterConfig) == 0 {
		c.PrefilterConfig = json.RawMessage("{}")
	}
	return c
}

// EnsureChannel returns the channel identified by (platform, platform_channel_id),
// creating it when it does not exist.
//
// maxWatched is the hard cap from CLAUDE.md: "cost cap enforced in code, not in
// discipline". The count and the insert happen inside one transaction holding
// pg_advisory_xact_lock, because two ingesters starting at the same moment
// would otherwise both count N-1 and both insert. An unwatched channel is
// neither counted nor capped — it costs nothing until someone watches it.
//
// An existing channel is returned as it is stored. Its stored settings win over
// the ones passed in: a caller re-announcing a channel must not silently rewrite
// a retention window someone chose deliberately.
func (db *DB) EnsureChannel(ctx context.Context, c Channel, maxWatched int) (Channel, error) {
	c = c.withDefaults()

	var out Channel
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, channelCapLockKey); err != nil {
			return fmt.Errorf("taking channel-cap lock: %w", err)
		}

		existing, err := scanChannel(tx.QueryRow(ctx,
			`SELECT `+channelColumns+` FROM channels
			 WHERE platform = $1 AND platform_channel_id = $2`,
			c.Platform, c.PlatformChannelID))
		if err == nil {
			out = existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("looking up channel: %w", err)
		}

		if c.Watched {
			var watched int
			if err := tx.QueryRow(ctx,
				`SELECT count(*) FROM channels WHERE watched`).Scan(&watched); err != nil {
				return fmt.Errorf("counting watched channels: %w", err)
			}
			if watched >= maxWatched {
				return fmt.Errorf("%w: %d of %d watched", ErrChannelCapReached, watched, maxWatched)
			}
		}

		out, err = scanChannel(tx.QueryRow(ctx, `
			INSERT INTO channels (
				platform, platform_channel_id, display_name, slug, timezone, watched,
				session_gap, retention_days, presence_retention_days, prefilter_config)
			VALUES ($1, $2, $3, $4, $5, $6, make_interval(secs => $7::double precision),
				$8, $9, $10::jsonb)
			RETURNING `+channelColumns,
			c.Platform, c.PlatformChannelID, c.DisplayName, c.Slug, c.Timezone, c.Watched,
			c.SessionGap.Seconds(), c.RetentionDays, c.PresenceRetentionDays,
			string(c.PrefilterConfig)))
		if err != nil {
			return fmt.Errorf("creating channel %s/%s: %w", c.Platform, c.Slug, err)
		}
		return nil
	})
	if err != nil {
		return Channel{}, err
	}
	return out, nil
}

// ChannelBySlug looks a channel up the way the recap URL does.
func (db *DB) ChannelBySlug(ctx context.Context, platform, slug string) (Channel, error) {
	c, err := scanChannel(db.pool.QueryRow(ctx,
		`SELECT `+channelColumns+` FROM channels WHERE platform = $1 AND slug = $2`,
		platform, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	if err != nil {
		return Channel{}, fmt.Errorf("looking up channel %s/%s: %w", platform, slug, err)
	}
	return c, nil
}

// WatchedChannels lists the channels ingestion should be running for.
func (db *DB) WatchedChannels(ctx context.Context) ([]Channel, error) {
	rows, err := db.pool.Query(ctx,
		`SELECT `+channelColumns+` FROM channels WHERE watched ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("listing watched channels: %w", err)
	}
	defer rows.Close()

	var out []Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning channel: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing watched channels: %w", err)
	}
	return out, nil
}

// channelByID reads a channel inside an existing transaction.
func channelByID(ctx context.Context, tx pgx.Tx, id int64) (Channel, error) {
	c, err := scanChannel(tx.QueryRow(ctx,
		`SELECT `+channelColumns+` FROM channels WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	if err != nil {
		return Channel{}, fmt.Errorf("looking up channel %d: %w", id, err)
	}
	return c, nil
}
