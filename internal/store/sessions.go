package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/jackc/pgx/v5"
)

// sessionLockClass namespaces the per-channel session lock.
//
// The two-argument form of pg_advisory_xact_lock takes int32s, so a channel id
// beyond that range would silently alias onto another channel's lock and let
// two ingesters open two sessions for one stream. Identity ids start at 1 and
// the MVP cap is 50 channels, so the check below never fires — but a silent
// aliasing bug is exactly the kind that surfaces years later as a duplicate
// recap, so it is checked rather than assumed.
const sessionLockClass = 0x41474C57 // "AGLW"

// Session is one stream, mirroring the sessions table.
//
// EndedAt is the zero time while the session is open. SourceSessionID is empty
// when the platform has no stream id of its own.
type Session struct {
	ID              int64
	ChannelID       int64
	SourceSessionID string

	StartedAt   time.Time
	LastEventAt time.Time
	EndedAt     time.Time
	LocalDate   time.Time

	State         string
	TimingQuality string
	CaptureRuns   int
	MessageCount  int
}

const sessionColumns = `
	id, channel_id, coalesce(source_session_id, ''), started_at, last_event_at,
	ended_at, local_date, state, timing_quality, capture_runs, message_count`

func scanSession(s scanner) (Session, error) {
	var out Session
	var endedAt *time.Time
	err := s.Scan(&out.ID, &out.ChannelID, &out.SourceSessionID, &out.StartedAt,
		&out.LastEventAt, &endedAt, &out.LocalDate, &out.State, &out.TimingQuality,
		&out.CaptureRuns, &out.MessageCount)
	if err != nil {
		return Session{}, err
	}
	if endedAt != nil {
		out.EndedAt = *endedAt
	}
	return out, nil
}

// lockChannelSessions serialises every session decision for one channel.
func lockChannelSessions(ctx context.Context, tx pgx.Tx, channelID int64) error {
	if channelID <= 0 || channelID > math.MaxInt32 {
		return fmt.Errorf("store: channel id %d is outside the advisory-lock range", channelID)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`,
		int32(sessionLockClass), int32(channelID)); err != nil {
		return fmt.Errorf("taking session lock for channel %d: %w", channelID, err)
	}
	return nil
}

// ResolveSession finds or opens the session an observation belongs to, and
// returns the capture ordinal for the run that is attaching.
//
// It is called once per capture run, not once per message: the returned ordinal
// is what orders one run's messages against another's within the same session.
//
// The decision is:
//
//  1. a platform stream id we have already seen is that session, whatever the
//     timing says;
//  2. otherwise the channel's open session, if ingest.ContinuesSession says the
//     observation falls inside the channel's gap — this is what stitches a
//     reconnect, an emulator restart or a second scroll pass into one stream
//     rather than two half recaps;
//  3. otherwise a new session.
//
// All of it runs under an advisory lock on the channel, because two ingesters
// starting together would otherwise both see no open session and both create
// one for the same stream.
func (db *DB) ResolveSession(ctx context.Context, channelID int64, sourceSessionID string, observedAt time.Time) (Session, int, error) {
	var out Session
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if err := lockChannelSessions(ctx, tx, channelID); err != nil {
			return err
		}
		ch, err := channelByID(ctx, tx, channelID)
		if err != nil {
			return err
		}

		if sourceSessionID != "" {
			found, err := scanSession(tx.QueryRow(ctx,
				`SELECT `+sessionColumns+` FROM sessions
				 WHERE channel_id = $1 AND source_session_id = $2`,
				channelID, sourceSessionID))
			switch {
			case err == nil:
				out, err = attachToSession(ctx, tx, found.ID, observedAt, sourceSessionID)
				return err
			case errors.Is(err, pgx.ErrNoRows):
				// Fall through to gap stitching.
			default:
				return fmt.Errorf("looking up session %q: %w", sourceSessionID, err)
			}
		}

		open, err := scanSession(tx.QueryRow(ctx,
			`SELECT `+sessionColumns+` FROM sessions
			 WHERE channel_id = $1 AND state = 'open'
			 ORDER BY last_event_at DESC LIMIT 1`, channelID))
		switch {
		case err == nil:
			// A different platform stream id is a different stream however
			// close the timing is, so the gap rule is only consulted when the
			// two ids do not actively disagree.
			idsAgree := sourceSessionID == "" || open.SourceSessionID == "" ||
				open.SourceSessionID == sourceSessionID
			if idsAgree && ingest.ContinuesSession(open.LastEventAt, observedAt, ch.SessionGap) {
				out, err = attachToSession(ctx, tx, open.ID, observedAt, sourceSessionID)
				return err
			}
		case errors.Is(err, pgx.ErrNoRows):
			// No open session; open one below.
		default:
			return fmt.Errorf("looking up open session for channel %d: %w", channelID, err)
		}

		// local_date is computed in Postgres rather than in Go so it uses the
		// server's tz database: the URL has to read as her date, and a
		// container without tzdata must not be able to make it read as UTC's.
		out, err = scanSession(tx.QueryRow(ctx, `
			INSERT INTO sessions (
				channel_id, source_session_id, started_at, last_event_at, local_date, capture_runs)
			VALUES ($1, NULLIF($2, ''), $3, $3, ($3 AT TIME ZONE $4)::date, 1)
			RETURNING `+sessionColumns,
			channelID, sourceSessionID, observedAt, ch.Timezone))
		if err != nil {
			return fmt.Errorf("opening session for channel %d: %w", channelID, err)
		}
		return nil
	})
	if err != nil {
		return Session{}, 0, err
	}
	return out, out.CaptureRuns, nil
}

// attachToSession records one more capture run against an existing session.
//
// last_event_at only ever moves forward: a scroll pass reaches backwards in
// time, and letting it drag the session's last event backwards would make the
// idle sweeper close a session that is still live.
func attachToSession(ctx context.Context, tx pgx.Tx, sessionID int64, observedAt time.Time, sourceSessionID string) (Session, error) {
	s, err := scanSession(tx.QueryRow(ctx, `
		UPDATE sessions SET
			last_event_at     = GREATEST(last_event_at, $2),
			capture_runs      = capture_runs + 1,
			source_session_id = COALESCE(source_session_id, NULLIF($3, ''))
		WHERE id = $1
		RETURNING `+sessionColumns, sessionID, observedAt, sourceSessionID))
	if err != nil {
		return Session{}, fmt.Errorf("attaching to session %d: %w", sessionID, err)
	}
	return s, nil
}

// SessionByID reads one session. Used by the ingester to report which session a
// capture file landed in, including on the re-ingest path where nothing was
// written and the session is only being looked up again.
func (db *DB) SessionByID(ctx context.Context, sessionID int64) (Session, error) {
	s, err := scanSession(db.pool.QueryRow(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE id = $1`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("reading session %d: %w", sessionID, err)
	}
	return s, nil
}

// CloseSession ends a session so the recap pipeline can pick it up.
//
// reason names what ended it ("run_end_record", "idle_sweep", "operator_stop").
// There is no column for it — the schema records that a session ended, not the
// story of how — so it exists for the caller's log line and for the error
// message when the close is refused. It is required rather than optional so
// that a close is never made without one.
func (db *DB) CloseSession(ctx context.Context, sessionID int64, endedAt time.Time, reason string) error {
	if reason == "" {
		return fmt.Errorf("store: closing session %d needs a reason", sessionID)
	}
	tag, err := db.pool.Exec(ctx, `
		UPDATE sessions SET state = 'closed', ended_at = $2
		WHERE id = $1 AND state = 'open'`, sessionID, endedAt)
	if err != nil {
		return fmt.Errorf("closing session %d (%s): %w", sessionID, reason, err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}

	var state string
	err = db.pool.QueryRow(ctx, `SELECT state FROM sessions WHERE id = $1`, sessionID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("closing session %d (%s): %w", sessionID, reason, err)
	}
	return fmt.Errorf("%w: session %d is %q (%s)", ErrSessionNotOpen, sessionID, state, reason)
}

// SweepIdleSessions closes every open session whose channel gap has elapsed.
//
// This is the only thing that ends a session when the capture died without
// writing a run_end record, and a crashed run is exactly the data we most want
// a recap for. Without the sweep a lost emulator would mean a session that
// stays open forever and a stream that is never recapped.
//
// ended_at is set to last_event_at, not to now: we know nothing happened after
// the last event, and stamping the sweep's own clock on it would invent an end
// time up to a session gap later than the truth.
func (db *DB) SweepIdleSessions(ctx context.Context, now time.Time) (int, error) {
	tag, err := db.pool.Exec(ctx, `
		UPDATE sessions s SET state = 'closed', ended_at = s.last_event_at
		FROM channels c
		WHERE s.channel_id = c.id
		  AND s.state = 'open'
		  AND s.last_event_at < $1::timestamptz - c.session_gap`, now)
	if err != nil {
		return 0, fmt.Errorf("sweeping idle sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// SessionsAwaitingRecap lists closed sessions that have no recap row yet,
// oldest first.
func (db *DB) SessionsAwaitingRecap(ctx context.Context, limit int) ([]Session, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT `+sessionColumns+` FROM sessions s
		WHERE s.state = 'closed'
		  AND NOT EXISTS (SELECT 1 FROM recaps r WHERE r.session_id = s.id)
		ORDER BY s.last_event_at
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("listing sessions awaiting recap: %w", err)
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning session: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing sessions awaiting recap: %w", err)
	}
	return out, nil
}

// MarkTimingApproximate records that this session's timing cannot be trusted to
// the wall clock, which is what makes the recap page omit "peak moment" and
// "the turn" rather than infer them from capture time.
//
// One-way: a session with one inexact message is approximate for good.
// InsertMessages sets this itself, so no caller can forget to.
func (db *DB) MarkTimingApproximate(ctx context.Context, sessionID int64) error {
	tag, err := db.pool.Exec(ctx,
		`UPDATE sessions SET timing_quality = 'approximate' WHERE id = $1`, sessionID)
	if err != nil {
		return fmt.Errorf("marking session %d approximate: %w", sessionID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
