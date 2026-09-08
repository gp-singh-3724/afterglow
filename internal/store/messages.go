package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/jackc/pgx/v5"
)

// Message is a stored chat line: the normalised message plus the two ids the
// database gives it.
type Message struct {
	ingest.Message

	ID        int64
	SessionID int64
}

// InsertResult reports what one batch did. Duplicates is everything the batch
// contained that the session already had, including rows repeated inside the
// batch itself — a scroll-and-dump capture re-emits the same message in every
// pass, so most of a run is duplicates by design.
type InsertResult struct {
	Inserted   int
	Duplicates int
}

// notOptedOut is the opt-out filter, inlined into every read that can lead to a
// quote. It is written once and pasted into each query rather than left to the
// caller, because a caller that forgets it publishes words from someone who
// asked us not to. m and c must be in scope as the message and its channel.
const notOptedOut = `
	NOT EXISTS (
		SELECT 1 FROM optouts o
		WHERE o.platform = c.platform
		  AND o.author_key = m.author_key
		  AND (o.channel_id IS NULL OR o.channel_id = m.channel_id))`

// quotableSQL is Message.Quotable() expressed in SQL, used to keep the volume
// down before the rows reach Go. Go's Quotable() is still the authority and is
// applied to every scanned row: the two agree on everything except exotic
// Unicode whitespace, and where they disagree the stricter one must win.
const quotableSQL = `
	m.kind = 'chat'
	AND m.text_source <> 'content_description'
	AND m.handle_confidence <> 'unknown'
	AND NOT m.truncated
	AND btrim(m.text) <> ''`

const messageColumns = `
	m.id, m.session_id, c.platform, c.platform_channel_id,
	coalesce(m.source_id, ''), m.author_handle, m.author_key,
	coalesce(m.author_source_id, ''), m.handle_confidence,
	m.text, m.inline, m.badges, m.kind, m.text_source, m.truncated,
	m.sent_at, m.sent_at_exact, m.captured_at, m.capture_ordinal, m.seq, m.extra`

func scanMessage(s scanner) (Message, error) {
	var m Message
	var platform, handleConfidence, kind, textSource string
	var inline, badges, extra []byte

	err := s.Scan(&m.ID, &m.SessionID, &platform, &m.ChannelKey,
		&m.SourceID, &m.AuthorHandle, &m.AuthorKey,
		&m.AuthorSourceID, &handleConfidence,
		&m.Text, &inline, &badges, &kind, &textSource, &m.Truncated,
		&m.SentAt, &m.SentAtExact, &m.CapturedAt, &m.CaptureOrdinal, &m.Seq, &extra)
	if err != nil {
		return Message{}, err
	}

	m.Platform = ingest.Platform(platform)
	m.HandleConfidence = ingest.HandleConfidence(handleConfidence)
	m.Kind = ingest.Kind(kind)
	m.TextSource = ingest.TextSource(textSource)
	if err := json.Unmarshal(inline, &m.Inline); err != nil {
		return Message{}, fmt.Errorf("decoding inline for message %d: %w", m.ID, err)
	}
	if err := json.Unmarshal(badges, &m.Badges); err != nil {
		return Message{}, fmt.Errorf("decoding badges for message %d: %w", m.ID, err)
	}
	m.Extra = json.RawMessage(extra)
	return m, nil
}

// dedupeScope is the namespace a message's dedupe key is derived under.
//
// capture/host/CONTRACT.md namespaces the wire msg_key by the capture's
// session_id string, and the parser has already verified every row against it.
// The store re-derives under its own session identity for one reason: a Bmiss
// session stitched from two capture files has no single wire session_id, so
// there is no wire value that would be stable across the very case dedupe
// exists for. UNIQUE (session_id, dedupe_key) is what actually scopes the key,
// and the property the contract protects — re-ingesting a file inserts nothing
// and changes nothing — is preserved exactly.
//
// The session id and NOTHING ELSE, deliberately. Keying off source_session_id
// when one is present looked equivalent and was not: attachToSession COALESCEs
// a wire id onto a session that opened without one, so the namespace changed
// underneath rows that had already been written and the same messages inserted
// a second time. A scope has to be immutable for the life of the session it
// scopes, and the session id is the only value here that is.
//
// A platform that supplies its own message id never reaches this: ingest.DedupeKey
// uses the id and ignores the scope.
func dedupeScope(s Session) string {
	return "afterglow:session:" + strconv.FormatInt(s.ID, 10)
}

// InsertMessages writes one capture run's messages into a session.
//
// Everything happens in one transaction: the rows land via CopyFrom into a temp
// table and move across with ON CONFLICT DO NOTHING, and the session counters
// and the author presence rows are recomputed from what is now stored.
//
// DO NOTHING, never DO UPDATE. The first observation of a message wins, which
// keeps capture order stable and makes re-ingesting a file mutate zero bytes.
// An UPDATE here would rewrite text that a published recap is quoting.
//
// capture_ordinal is the store's to assign, not the source's: it comes from
// Session.CaptureRuns, which ResolveSession has just incremented. See the note
// in ingest/bmiss/convert.go.
func (db *DB) InsertMessages(ctx context.Context, s Session, msgs []ingest.Message) (InsertResult, error) {
	if len(msgs) == 0 {
		return InsertResult{}, nil
	}
	if s.ID == 0 || s.ChannelID == 0 {
		return InsertResult{}, fmt.Errorf("store: InsertMessages needs a resolved session")
	}

	ordinal := s.CaptureRuns
	if ordinal < 1 {
		ordinal = 1
	}
	scope := dedupeScope(s)

	rows := make([][]any, 0, len(msgs))
	for i, m := range msgs {
		inline, err := marshalJSON(m.Inline, "[]")
		if err != nil {
			return InsertResult{}, fmt.Errorf("encoding inline of message %d: %w", i, err)
		}
		badges, err := marshalJSON(m.Badges, "[]")
		if err != nil {
			return InsertResult{}, fmt.Errorf("encoding badges of message %d: %w", i, err)
		}
		extra := string(m.Extra)
		if extra == "" {
			extra = "{}"
		}
		key := ingest.DedupeKey(m, scope)

		rows = append(rows, []any{
			key[:], m.SourceID, m.AuthorHandle, m.AuthorKey, m.AuthorSourceID,
			m.Text, inline, badges, string(m.Kind), string(m.TextSource),
			string(m.HandleConfidence), m.Truncated,
			m.SentAt, m.SentAtExact, m.CapturedAt, m.Seq, extra,
		})
	}

	inserted := 0
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		// JSON travels as text and is cast on the way in, so a malformed value
		// fails loudly at the cast instead of depending on the binary-copy
		// encoding of jsonb.
		if _, err := tx.Exec(ctx, `
			CREATE TEMP TABLE ingest_batch (
				dedupe_key        BYTEA   NOT NULL,
				source_id         TEXT    NOT NULL,
				author_handle     TEXT    NOT NULL,
				author_key        TEXT    NOT NULL,
				author_source_id  TEXT    NOT NULL,
				text              TEXT    NOT NULL,
				inline            TEXT    NOT NULL,
				badges            TEXT    NOT NULL,
				kind              TEXT    NOT NULL,
				text_source       TEXT    NOT NULL,
				handle_confidence TEXT    NOT NULL,
				truncated         BOOLEAN NOT NULL,
				sent_at           TIMESTAMPTZ NOT NULL,
				sent_at_exact     BOOLEAN NOT NULL,
				captured_at       TIMESTAMPTZ NOT NULL,
				seq               INTEGER NOT NULL,
				extra             TEXT    NOT NULL
			) ON COMMIT DROP`); err != nil {
			return fmt.Errorf("creating ingest batch table: %w", err)
		}

		copied, err := tx.CopyFrom(ctx,
			pgx.Identifier{"ingest_batch"},
			[]string{"dedupe_key", "source_id", "author_handle", "author_key",
				"author_source_id", "text", "inline", "badges", "kind", "text_source",
				"handle_confidence", "truncated", "sent_at", "sent_at_exact",
				"captured_at", "seq", "extra"},
			pgx.CopyFromRows(rows))
		if err != nil {
			return fmt.Errorf("copying %d messages into the batch table: %w", len(rows), err)
		}
		if int(copied) != len(rows) {
			return fmt.Errorf("store: copied %d of %d messages", copied, len(rows))
		}

		// DISTINCT ON collapses the repeats a scroll pass produces before the
		// insert sees them, picking the lowest seq so that "the first
		// observation wins" is decided here rather than by row order.
		tag, err := tx.Exec(ctx, `
			INSERT INTO messages (
				channel_id, session_id, source_id, dedupe_key, author_handle, author_key,
				author_source_id, text, inline, badges, kind, text_source,
				handle_confidence, truncated, sent_at, sent_at_exact, captured_at,
				capture_ordinal, seq, extra, expires_at)
			SELECT $1, $2, NULLIF(b.source_id, ''), b.dedupe_key, b.author_handle, b.author_key,
				NULLIF(b.author_source_id, ''), b.text, b.inline::jsonb, b.badges::jsonb,
				b.kind, b.text_source, b.handle_confidence, b.truncated, b.sent_at,
				b.sent_at_exact, b.captured_at, $3, b.seq, b.extra::jsonb,
				b.captured_at + make_interval(days => c.retention_days)
			FROM (
				SELECT DISTINCT ON (dedupe_key) * FROM ingest_batch ORDER BY dedupe_key, seq
			) b
			JOIN channels c ON c.id = $1
			ON CONFLICT (session_id, dedupe_key) DO NOTHING`,
			s.ChannelID, s.ID, ordinal)
		if err != nil {
			return fmt.Errorf("inserting messages into session %d: %w", s.ID, err)
		}
		inserted = int(tag.RowsAffected())

		// Recomputed rather than incremented, so that a re-ingest and a first
		// ingest leave the session in the same state. last_event_at only moves
		// forward, for the reason in attachToSession.
		if _, err := tx.Exec(ctx, `
			UPDATE sessions SET
				message_count = (SELECT count(*) FROM messages WHERE session_id = $1),
				last_event_at = GREATEST(last_event_at,
					(SELECT max(captured_at) FROM messages WHERE session_id = $1))
			WHERE id = $1`, s.ID); err != nil {
			return fmt.Errorf("updating session %d counters: %w", s.ID, err)
		}

		// Set here rather than left to the caller: a session holding one
		// message with no real send time is approximate, and the page decides
		// whether "peak moment" may render from this flag alone.
		if _, err := tx.Exec(ctx, `
			UPDATE sessions SET timing_quality = 'approximate'
			WHERE id = $1 AND timing_quality <> 'approximate'
			  AND EXISTS (SELECT 1 FROM messages WHERE session_id = $1 AND NOT sent_at_exact)`,
			s.ID); err != nil {
			return fmt.Errorf("marking session %d approximate: %w", s.ID, err)
		}

		// Presence, never words. Aggregated from the stored messages so it is
		// identical whether one run or five produced them. Rows we cannot
		// credit to anybody are left out; expires_at runs off the session's own
		// start so a re-ingest does not extend the window.
		if _, err := tx.Exec(ctx, `
			INSERT INTO author_sessions (
				channel_id, author_key, session_id, display_handle, message_count,
				first_at, last_at, expires_at)
			SELECT $1, m.author_key, $2,
				(ARRAY_AGG(m.author_handle ORDER BY m.capture_ordinal, m.seq))[1],
				count(*), min(m.sent_at), max(m.sent_at),
				s.started_at + make_interval(days => c.presence_retention_days)
			FROM messages m
			JOIN sessions s ON s.id = m.session_id
			JOIN channels c ON c.id = m.channel_id
			WHERE m.session_id = $2
			  AND m.author_key <> ''
			  AND m.handle_confidence <> 'unknown'
			GROUP BY m.author_key, s.started_at, c.presence_retention_days
			ON CONFLICT (channel_id, author_key, session_id) DO UPDATE SET
				display_handle = EXCLUDED.display_handle,
				message_count  = EXCLUDED.message_count,
				first_at       = EXCLUDED.first_at,
				last_at        = EXCLUDED.last_at,
				expires_at     = EXCLUDED.expires_at`,
			s.ChannelID, s.ID); err != nil {
			return fmt.Errorf("updating presence for session %d: %w", s.ID, err)
		}
		return nil
	})
	if err != nil {
		return InsertResult{}, err
	}
	return InsertResult{Inserted: inserted, Duplicates: len(msgs) - inserted}, nil
}

// marshalJSON encodes a slice, substituting empty for nil so the column's NOT
// NULL default shape is preserved.
func marshalJSON(v any, empty string) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if string(b) == "null" {
		return empty, nil
	}
	return string(b), nil
}

// SessionLog returns a session's messages in capture order — the order the
// prefilter reads them in. Opted-out authors are already gone.
func (db *DB) SessionLog(ctx context.Context, sessionID int64) ([]Message, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT `+messageColumns+`
		FROM messages m
		JOIN channels c ON c.id = m.channel_id
		WHERE m.session_id = $1 AND `+notOptedOut+`
		ORDER BY m.capture_ordinal, m.seq`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("reading log for session %d: %w", sessionID, err)
	}
	return collectMessages(rows, sessionID)
}

// RecapCandidates returns the messages that may be shown to the model: quotable
// ones, from authors who said at least minAuthorMessages things this session,
// with opted-out authors removed.
//
// The author threshold is applied in SQL because it is a prefilter, and the
// prefilter is load-bearing rather than an optimisation — ten thousand raw lines
// is roughly thirty times the token budget for one recap.
//
// The threshold counts everything creditable to an author, joins and gifts
// included: someone who arrived, sat through the stream and said one thing at
// the end is a real presence, not a drive-by.
func (db *DB) RecapCandidates(ctx context.Context, sessionID int64, minAuthorMessages int) ([]Message, error) {
	rows, err := db.pool.Query(ctx, `
		WITH author_counts AS (
			SELECT author_key, count(*) AS n
			FROM messages
			WHERE session_id = $1 AND author_key <> '' AND handle_confidence <> 'unknown'
			GROUP BY author_key
		)
		SELECT `+messageColumns+`
		FROM messages m
		JOIN channels c ON c.id = m.channel_id
		JOIN author_counts a ON a.author_key = m.author_key
		WHERE m.session_id = $1
		  AND a.n >= $2
		  AND `+quotableSQL+`
		  AND `+notOptedOut+`
		ORDER BY m.capture_ordinal, m.seq`, sessionID, minAuthorMessages)
	if err != nil {
		return nil, fmt.Errorf("reading candidates for session %d: %w", sessionID, err)
	}
	out, err := collectMessages(rows, sessionID)
	if err != nil {
		return nil, err
	}

	// The Go gate has the last word. Anything the SQL predicate let through
	// that Quotable() refuses does not get to be a candidate.
	kept := out[:0]
	for _, m := range out {
		if m.Quotable() {
			kept = append(kept, m)
		}
	}
	return kept, nil
}

// MessageByID reads one message, for verifying a quote against its source.
func (db *DB) MessageByID(ctx context.Context, id int64) (Message, error) {
	m, err := scanMessage(db.pool.QueryRow(ctx, `
		SELECT `+messageColumns+`
		FROM messages m JOIN channels c ON c.id = m.channel_id
		WHERE m.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("reading message %d: %w", id, err)
	}
	return m, nil
}

func collectMessages(rows pgx.Rows, sessionID int64) ([]Message, error) {
	defer rows.Close()

	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning message in session %d: %w", sessionID, err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading messages for session %d: %w", sessionID, err)
	}
	return out, nil
}
