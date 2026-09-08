package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// AuthorSession is one row of presence: that a handle was here, on this night,
// this often. It is the whole input to relationship scoring.
//
// There is no text field and there must never be one. Presence outlives raw
// chat by design, and the reason that is acceptable is that presence is a few
// integers rather than what somebody said.
type AuthorSession struct {
	AuthorKey      string
	DisplayHandle  string
	SessionID      int64
	SessionOrdinal int
	SessionDate    time.Time
	MessageCount   int
	FirstAt        time.Time
}

// channelSessionOrdinals numbers a channel's sessions 1..n in the order they
// started. The id tiebreak keeps the numbering stable when two sessions somehow
// share a start instant.
const channelSessionOrdinals = `
	SELECT id, local_date, ROW_NUMBER() OVER (ORDER BY started_at, id) AS ordinal
	FROM sessions WHERE channel_id = $1`

// AuthorHistory returns the presence rows for every session of this channel
// strictly earlier than beforeSessionOrdinal.
//
// Strictly earlier is the point. Scoring "kai has been at 47 of your last 50"
// must not count tonight, and excluding the session being recapped is also what
// stops a recap changing when it is regenerated a week later — the history it
// was scored against is frozen behind it.
//
// Opted-out authors are not filtered here: this table holds no words, and the
// opt-out is enforced where a quote can actually be produced (RecapCandidates,
// SaveRecap and RecapForPage).
func (db *DB) AuthorHistory(ctx context.Context, channelID int64, beforeSessionOrdinal int) ([]AuthorSession, error) {
	rows, err := db.pool.Query(ctx, `
		WITH ordered AS (`+channelSessionOrdinals+`)
		SELECT a.author_key, a.display_handle, a.session_id, o.ordinal, o.local_date,
		       a.message_count, a.first_at
		FROM author_sessions a
		JOIN ordered o ON o.id = a.session_id
		WHERE a.channel_id = $1 AND o.ordinal < $2
		ORDER BY o.ordinal, a.author_key`, channelID, beforeSessionOrdinal)
	if err != nil {
		return nil, fmt.Errorf("reading author history for channel %d: %w", channelID, err)
	}
	defer rows.Close()

	var out []AuthorSession
	for rows.Next() {
		var a AuthorSession
		var ordinal int64
		if err := rows.Scan(&a.AuthorKey, &a.DisplayHandle, &a.SessionID, &ordinal,
			&a.SessionDate, &a.MessageCount, &a.FirstAt); err != nil {
			return nil, fmt.Errorf("scanning author history: %w", err)
		}
		a.SessionOrdinal = int(ordinal)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading author history for channel %d: %w", channelID, err)
	}
	return out, nil
}

// SessionAttendance returns the presence rows for ONE session: who was in the
// room that night, under the handle they were there as.
//
// Unthresholded on purpose, and that is the whole point of it existing beside
// RecapCandidates. RecapCandidates applies a message floor because it is
// assembling a set for the model to read; "68 people in chat" is a claim about
// the room, and counting it from the candidate set prints a number well below
// the truth while quietly deleting most first-time speakers from the page.
//
// Opted-out authors are excluded. Being counted is harmless on its own, but the
// same rows decide who is NAMED in "who came back" and "new voices", and the
// registry has to reach every surface a handle can appear on.
func (db *DB) SessionAttendance(ctx context.Context, sessionID int64) ([]AuthorSession, error) {
	rows, err := db.pool.Query(ctx, `
		WITH ordered AS (
			SELECT id, local_date, ROW_NUMBER() OVER (ORDER BY started_at, id) AS ordinal
			FROM sessions
			WHERE channel_id = (SELECT channel_id FROM sessions WHERE id = $1)
		)
		SELECT a.author_key, a.display_handle, a.session_id, o.ordinal, o.local_date,
		       a.message_count, a.first_at
		FROM author_sessions a
		JOIN ordered o ON o.id = a.session_id
		JOIN channels c ON c.id = a.channel_id
		WHERE a.session_id = $1
		  AND NOT EXISTS (
		      SELECT 1 FROM optouts x
		      WHERE x.platform = c.platform
		        AND x.author_key = a.author_key
		        AND (x.channel_id IS NULL OR x.channel_id = a.channel_id))
		ORDER BY a.author_key`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("reading attendance for session %d: %w", sessionID, err)
	}
	defer rows.Close()

	var out []AuthorSession
	for rows.Next() {
		var a AuthorSession
		var ordinal int64
		if err := rows.Scan(&a.AuthorKey, &a.DisplayHandle, &a.SessionID, &ordinal,
			&a.SessionDate, &a.MessageCount, &a.FirstAt); err != nil {
			return nil, fmt.Errorf("scanning attendance for session %d: %w", sessionID, err)
		}
		a.SessionOrdinal = int(ordinal)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading attendance for session %d: %w", sessionID, err)
	}
	return out, nil
}

// SessionOrdinal reports where a session sits in its channel's captured history
// and how many sessions there are, both 1-based counts of captured streams.
//
// "Your last 50 streams" means the last 50 we captured. On Bmiss there is no
// other list to compare against, so the store never pretends to know about
// streams it did not see.
func (db *DB) SessionOrdinal(ctx context.Context, channelID, sessionID int64) (int, int, error) {
	var ordinal, total int64
	err := db.pool.QueryRow(ctx, `
		WITH ordered AS (`+channelSessionOrdinals+`)
		SELECT o.ordinal, (SELECT count(*) FROM ordered)
		FROM ordered o WHERE o.id = $2`, channelID, sessionID).Scan(&ordinal, &total)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, ErrNotFound
	}
	if err != nil {
		return 0, 0, fmt.Errorf("reading ordinal of session %d: %w", sessionID, err)
	}
	return int(ordinal), int(total), nil
}
