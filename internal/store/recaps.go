package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// recapBudgetLockKey serialises the per-day budget check with the insert it
// guards, for the same reason the channel cap has a lock: two recap runs
// starting together would otherwise both see budget-1 and both spend it.
const recapBudgetLockKey int64 = 0x4166746572676C72 // "Aftergl r"

// Recap is one generated recap, mirroring the recaps table. Everything after
// Visibility is the generation audit trail, kept so a recap can be explained
// months later.
type Recap struct {
	ID         int64
	ChannelID  int64
	SessionID  int64
	LocalDate  time.Time
	Ordinal    int
	State      string
	Visibility string
	Stats      json.RawMessage

	Model           string
	SystemPromptSHA []byte
	CandidateSetSHA []byte
	InputTokens     int
	OutputTokens    int
	CostUSD         float64
	RejectionCount  int

	Error       string
	ApprovedAt  time.Time
	GeneratedAt time.Time
	CreatedAt   time.Time
}

// RecapQuote is one quoted message with the provenance snapshot taken when it
// was chosen. Text is byte-for-byte what the viewer typed; nothing in this
// package writes to it.
type RecapQuote struct {
	ID        int64
	RecapID   int64
	MessageID int64

	Slot string
	Rank int

	AuthorHandle string
	AuthorKey    string
	Text         string
	TextSHA256   []byte
	SentAt       time.Time

	Standing       string
	HostileVerdict string
	YankedAt       time.Time
}

// RecapPage is everything one rendered page needs.
type RecapPage struct {
	Recap   Recap
	Channel Channel
	Quotes  []RecapQuote
}

// Unprefixed, so the same list serves a SELECT and an INSERT ... RETURNING.
const recapColumns = `
	id, channel_id, session_id, local_date, ordinal, state, visibility,
	stats, coalesce(model, ''), system_prompt_sha, candidate_set_sha,
	coalesce(input_tokens, 0), coalesce(output_tokens, 0),
	coalesce(cost_usd, 0)::float8, rejection_count, coalesce(error, ''),
	approved_at, generated_at, created_at`

func scanRecap(s scanner) (Recap, error) {
	var r Recap
	var stats []byte
	var approvedAt, generatedAt *time.Time

	err := s.Scan(&r.ID, &r.ChannelID, &r.SessionID, &r.LocalDate, &r.Ordinal, &r.State,
		&r.Visibility, &stats, &r.Model, &r.SystemPromptSHA, &r.CandidateSetSHA,
		&r.InputTokens, &r.OutputTokens, &r.CostUSD, &r.RejectionCount, &r.Error,
		&approvedAt, &generatedAt, &r.CreatedAt)
	if err != nil {
		return Recap{}, err
	}
	r.Stats = json.RawMessage(stats)
	if approvedAt != nil {
		r.ApprovedAt = *approvedAt
	}
	if generatedAt != nil {
		r.GeneratedAt = *generatedAt
	}
	return r, nil
}

const recapQuoteColumns = `
	q.id, q.recap_id, q.message_id, q.slot, q.rank, q.author_handle, q.author_key,
	q.text, q.text_sha256, q.sent_at, q.standing, coalesce(q.hostile_verdict, ''),
	q.yanked_at`

func scanRecapQuote(s scanner) (RecapQuote, error) {
	var q RecapQuote
	var yankedAt *time.Time
	err := s.Scan(&q.ID, &q.RecapID, &q.MessageID, &q.Slot, &q.Rank, &q.AuthorHandle,
		&q.AuthorKey, &q.Text, &q.TextSHA256, &q.SentAt, &q.Standing, &q.HostileVerdict,
		&yankedAt)
	if err != nil {
		return RecapQuote{}, err
	}
	if yankedAt != nil {
		q.YankedAt = *yankedAt
	}
	return q, nil
}

// BeginRecap reserves the recap row for a session, before any model call.
//
// maxPerDay is the second half of the cost cap: the count and the insert run
// under one advisory lock, and the budget is spent at reservation time rather
// than at completion, so a run that crashes mid-generation has still cost its
// slot. Money is spent by starting the work, not by finishing it.
//
// budgetDay is the day whose recap budget this reservation spends, which is
// almost always "now". It is NOT the date the recap lives at: recaps.local_date
// is copied from sessions.local_date, which Postgres computed in the channel's
// own timezone when the session opened.
//
// The two were one parameter and that was wrong. A stream that runs past
// midnight, an idle sweep that fires the next morning, or a backfill of three
// old streams in one afternoon all put the generating machine's calendar day on
// the page and in the URL — and channels.timezone exists precisely because the
// date has to read as HER date. A backfill also collided three different nights
// into one day's (channel_id, local_date, ordinal) namespace.
//
// The budget window is a half-open range over created_at, which
// recaps_created_at_idx serves — a (created_at::date) index is impossible
// because that cast depends on the session TimeZone and so is not IMMUTABLE.
//
// A session that already has a recap row returns that row, unchanged and
// without spending budget: the reservation was already made, and its State says
// whether it succeeded.
func (db *DB) BeginRecap(ctx context.Context, sessionID int64, budgetDay time.Time, maxPerDay int) (Recap, error) {
	dayStart := time.Date(budgetDay.Year(), budgetDay.Month(), budgetDay.Day(), 0, 0, 0, 0, time.UTC)

	var out Recap
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, recapBudgetLockKey); err != nil {
			return fmt.Errorf("taking recap-budget lock: %w", err)
		}

		existing, err := scanRecap(tx.QueryRow(ctx,
			`SELECT `+recapColumns+` FROM recaps WHERE session_id = $1`, sessionID))
		if err == nil {
			out = existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("looking up recap for session %d: %w", sessionID, err)
		}

		var spent int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM recaps
			WHERE created_at >= $1 AND created_at < $1 + interval '1 day'`,
			dayStart).Scan(&spent); err != nil {
			return fmt.Errorf("counting today's recaps: %w", err)
		}
		if spent >= maxPerDay {
			return fmt.Errorf("%w: %d of %d on %s",
				ErrRecapBudgetExhausted, spent, maxPerDay, dayStart.Format("2006-01-02"))
		}

		var channelID int64
		var localDate time.Time
		if err := tx.QueryRow(ctx,
			`SELECT channel_id, local_date FROM sessions WHERE id = $1`, sessionID).
			Scan(&channelID, &localDate); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("reading session %d: %w", sessionID, err)
		}

		// The ordinal keeps two streams on one day from colliding on the URL,
		// and it is numbered within the SESSION's day, not the generator's.
		out, err = scanRecap(tx.QueryRow(ctx, `
			INSERT INTO recaps (channel_id, session_id, local_date, ordinal)
			VALUES ($1, $2, $3,
				(SELECT coalesce(max(ordinal), 0) + 1 FROM recaps
				 WHERE channel_id = $1 AND local_date = $3))
			RETURNING `+recapColumns,
			channelID, sessionID, localDate))
		if err != nil {
			return fmt.Errorf("reserving recap for session %d: %w", sessionID, err)
		}
		return nil
	})
	if err != nil {
		return Recap{}, err
	}
	return out, nil
}

// SaveRecap stores the model's selection and the audit trail, in one
// transaction, after verifying every quote against the message it claims.
//
// A quote must come from the recap's own session, be quotable in the first
// place, come from an author who has not opted out, and match its source
// message byte-for-byte on text, handle, author key and send time, with a
// text_sha256 that is genuinely the hash of that text. Any mismatch stores
// nothing at all and returns ErrProvenanceMismatch: a partially saved recap
// would be a page that quotes something nobody said, which is the one bug
// CLAUDE.md calls product-destroying.
//
// State is not touched. A saved recap is still pending and still unreachable
// until ApproveRecap.
func (db *DB) SaveRecap(ctx context.Context, r Recap, quotes []RecapQuote) error {
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		stored, err := scanRecap(tx.QueryRow(ctx,
			`SELECT `+recapColumns+` FROM recaps WHERE id = $1 FOR UPDATE`, r.ID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("reading recap %d: %w", r.ID, err)
		}

		if err := verifyQuotes(ctx, tx, stored, quotes); err != nil {
			return err
		}

		stats := string(r.Stats)
		if _, err := tx.Exec(ctx, `
			UPDATE recaps SET
				stats             = coalesce(NULLIF($2, '')::jsonb, '{}'::jsonb),
				model             = NULLIF($3, ''),
				system_prompt_sha = $4,
				candidate_set_sha = $5,
				input_tokens      = $6,
				output_tokens     = $7,
				cost_usd          = $8::float8::numeric,
				rejection_count   = $9,
				generated_at      = now()
			WHERE id = $1`,
			r.ID, stats, r.Model, r.SystemPromptSHA, r.CandidateSetSHA,
			r.InputTokens, r.OutputTokens, r.CostUSD, r.RejectionCount); err != nil {
			return fmt.Errorf("saving recap %d: %w", r.ID, err)
		}

		// Yanked rows survive a regeneration: the yank is an audit record, and
		// dropping it would let a message someone asked us to remove come back.
		if _, err := tx.Exec(ctx,
			`DELETE FROM recap_quotes WHERE recap_id = $1 AND yanked_at IS NULL`, r.ID); err != nil {
			return fmt.Errorf("clearing quotes of recap %d: %w", r.ID, err)
		}

		for _, q := range quotes {
			if _, err := tx.Exec(ctx, `
				INSERT INTO recap_quotes (
					recap_id, message_id, slot, rank, author_handle, author_key, text,
					text_sha256, sent_at, standing, hostile_verdict)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''))`,
				r.ID, q.MessageID, q.Slot, q.Rank, q.AuthorHandle, q.AuthorKey, q.Text,
				q.TextSHA256, q.SentAt, q.Standing, q.HostileVerdict); err != nil {
				return fmt.Errorf("storing quote of message %d: %w", q.MessageID, err)
			}
		}
		return nil
	})
}

// verifyQuotes proves every quote against its source message. It reads nothing
// it does not compare and repairs nothing it finds wrong.
func verifyQuotes(ctx context.Context, tx pgx.Tx, r Recap, quotes []RecapQuote) error {
	for _, q := range quotes {
		var yanked bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM recap_quotes
				WHERE recap_id = $1 AND message_id = $2 AND yanked_at IS NOT NULL)`,
			r.ID, q.MessageID).Scan(&yanked); err != nil {
			return fmt.Errorf("checking yanks for message %d: %w", q.MessageID, err)
		}
		if yanked {
			return fmt.Errorf("%w: message %d was yanked from recap %d",
				ErrQuoteYanked, q.MessageID, r.ID)
		}

		var (
			sessionID                        int64
			text, handle, authorKey          string
			kind, textSource, confidence     string
			truncated, optedOut              bool
			sentAt                           time.Time
			channelID                        int64
			handleMatches, sentAtIsIdentical bool
		)
		err := tx.QueryRow(ctx, `
			SELECT m.session_id, m.channel_id, m.text, m.author_handle, m.author_key,
			       m.kind, m.text_source, m.handle_confidence, m.truncated, m.sent_at,
			       EXISTS (
			           SELECT 1 FROM optouts o
			           JOIN channels c ON c.id = m.channel_id
			           WHERE o.platform = c.platform AND o.author_key = m.author_key
			             AND (o.channel_id IS NULL OR o.channel_id = m.channel_id))
			FROM messages m WHERE m.id = $1`, q.MessageID).
			Scan(&sessionID, &channelID, &text, &handle, &authorKey, &kind, &textSource,
				&confidence, &truncated, &sentAt, &optedOut)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: message %d does not exist", ErrProvenanceMismatch, q.MessageID)
		}
		if err != nil {
			return fmt.Errorf("verifying quote of message %d: %w", q.MessageID, err)
		}

		sum := sha256.Sum256([]byte(q.Text))
		handleMatches = handle == q.AuthorHandle && authorKey == q.AuthorKey
		sentAtIsIdentical = sentAt.Equal(q.SentAt)

		quotableInDB := kind == "chat" && textSource != "content_description" &&
			confidence != "unknown" && !truncated && len(bytes.TrimSpace([]byte(text))) > 0

		switch {
		case sessionID != r.SessionID:
			return fmt.Errorf("%w: message %d belongs to session %d, recap %d covers session %d",
				ErrProvenanceMismatch, q.MessageID, sessionID, r.ID, r.SessionID)
		case text != q.Text:
			return fmt.Errorf("%w: quoted text of message %d is not what the message says",
				ErrProvenanceMismatch, q.MessageID)
		case !handleMatches:
			return fmt.Errorf("%w: quote of message %d attributes it to the wrong author",
				ErrProvenanceMismatch, q.MessageID)
		case !sentAtIsIdentical:
			return fmt.Errorf("%w: quote of message %d carries the wrong send time",
				ErrProvenanceMismatch, q.MessageID)
		case !bytes.Equal(sum[:], q.TextSHA256):
			return fmt.Errorf("%w: text_sha256 of message %d is not the hash of its text",
				ErrProvenanceMismatch, q.MessageID)
		case !quotableInDB:
			return fmt.Errorf("%w: message %d is not quotable (kind %q, source %q)",
				ErrProvenanceMismatch, q.MessageID, kind, textSource)
		case optedOut:
			return fmt.Errorf("%w: author of message %d has opted out",
				ErrProvenanceMismatch, q.MessageID)
		}
	}
	return nil
}

// ApproveRecap makes a recap reachable at its URL.
//
// Recaps are created pending, and nothing else in this package sets state to
// ready. A human reads it first — the strongest available guard against
// publishing a page that quotes something nobody said.
func (db *DB) ApproveRecap(ctx context.Context, recapID int64) error {
	tag, err := db.pool.Exec(ctx, `
		UPDATE recaps SET state = 'ready', approved_at = now(), error = NULL
		WHERE id = $1 AND state IN ('pending', 'generating')`, recapID)
	if err != nil {
		return fmt.Errorf("approving recap %d: %w", recapID, err)
	}
	if tag.RowsAffected() == 0 {
		return recapUpdateFailure(ctx, db, recapID, "approve")
	}
	return nil
}

// FailRecap records that generation failed and why. A failed recap is a logged
// failure, never a half-rendered page: state stops it reaching its URL at all.
func (db *DB) FailRecap(ctx context.Context, recapID int64, cause string) error {
	if cause == "" {
		return fmt.Errorf("store: failing recap %d needs a cause", recapID)
	}
	tag, err := db.pool.Exec(ctx,
		`UPDATE recaps SET state = 'failed', error = $2 WHERE id = $1`, recapID, cause)
	if err != nil {
		return fmt.Errorf("failing recap %d: %w", recapID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetVisibility switches a recap between public and unlisted. Unlisted is the
// default because the people quoted never agreed to a public page.
func (db *DB) SetVisibility(ctx context.Context, recapID int64, visibility string) error {
	if visibility != "public" && visibility != "unlisted" {
		return fmt.Errorf("store: %q is not a recap visibility", visibility)
	}
	tag, err := db.pool.Exec(ctx,
		`UPDATE recaps SET visibility = $2 WHERE id = $1`, recapID, visibility)
	if err != nil {
		return fmt.Errorf("setting visibility of recap %d: %w", recapID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// YankQuote removes a quote from every rendering of its recap, no questions
// asked. The row stays so the removal is auditable and the message can never be
// re-selected. Yanking twice is not an error; the first yank stands.
func (db *DB) YankQuote(ctx context.Context, quoteID int64) error {
	tag, err := db.pool.Exec(ctx,
		`UPDATE recap_quotes SET yanked_at = coalesce(yanked_at, now()) WHERE id = $1`, quoteID)
	if err != nil {
		return fmt.Errorf("yanking quote %d: %w", quoteID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// YankedMessageIDs returns the messages that have been yanked from a session's
// recap, so the prefilter can drop them before anything is assembled.
//
// A yank is not only "do not render this": it is "do not publish this again".
// The store refuses a re-selected yanked message at SaveRecap, which is the
// right last line of defence but a terrible first one -- it aborts the whole
// transaction after both model calls have been paid for. This is the first
// line: prefilter S1 removes them, so the model is never shown the message and
// cannot pick it.
//
// A session with no recap row yet has nothing yanked, which is an empty map and
// not an error.
func (db *DB) YankedMessageIDs(ctx context.Context, sessionID int64) (map[int64]bool, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT q.message_id
		FROM recap_quotes q
		JOIN recaps r ON r.id = q.recap_id
		WHERE r.session_id = $1 AND q.yanked_at IS NOT NULL`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("reading yanked quotes of session %d: %w", sessionID, err)
	}
	defer rows.Close()

	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning a yanked quote of session %d: %w", sessionID, err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading yanked quotes of session %d: %w", sessionID, err)
	}
	return out, nil
}

// RecapForPage loads everything the public page renders.
//
// Only a ready recap exists as far as this function is concerned; anything else
// is ErrNotFound, so a pending or failed recap cannot leak through a handler
// that forgot to check state.
//
// The quote query re-joins each quote to its message and drops any whose frozen
// provenance no longer matches, along with yanked quotes and opted-out authors.
// All three exclusions are inline rather than left to the caller, because a
// caller that forgets one publishes something it had no right to.
func (db *DB) RecapForPage(ctx context.Context, platform, slug string, date time.Time, ordinal int) (RecapPage, error) {
	day := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)

	ch, err := db.ChannelBySlug(ctx, platform, slug)
	if err != nil {
		return RecapPage{}, err
	}

	recap, err := scanRecap(db.pool.QueryRow(ctx, `
		SELECT `+recapColumns+` FROM recaps
		WHERE channel_id = $1 AND local_date = $2 AND ordinal = $3
		  AND state = 'ready'`, ch.ID, day, ordinal))
	if errors.Is(err, pgx.ErrNoRows) {
		return RecapPage{}, ErrNotFound
	}
	if err != nil {
		return RecapPage{}, fmt.Errorf("reading recap %s/%s/%s: %w",
			platform, slug, day.Format("2006-01-02"), err)
	}

	rows, err := db.pool.Query(ctx, `
		SELECT `+recapQuoteColumns+`
		FROM recap_quotes q
		JOIN messages m ON m.id = q.message_id
		JOIN channels c ON c.id = m.channel_id
		WHERE q.recap_id = $1
		  AND q.yanked_at IS NULL
		  AND q.text = m.text
		  AND q.author_handle = m.author_handle
		  AND q.author_key = m.author_key
		  AND q.sent_at = m.sent_at
		  AND `+quotableSQL+`
		  AND `+notOptedOut+`
		ORDER BY CASE q.slot
			WHEN 'message_of_the_night' THEN 0
			WHEN 'wall' THEN 1
			WHEN 'peak' THEN 2
			ELSE 3
		END, q.rank`, recap.ID)
	if err != nil {
		return RecapPage{}, fmt.Errorf("reading quotes of recap %d: %w", recap.ID, err)
	}
	defer rows.Close()

	var quotes []RecapQuote
	for rows.Next() {
		q, err := scanRecapQuote(rows)
		if err != nil {
			return RecapPage{}, fmt.Errorf("scanning quote of recap %d: %w", recap.ID, err)
		}
		// The join proved the quote still matches its message. This proves the
		// frozen hash matches the frozen text, which nothing but corruption can
		// break — and a corrupt page must fail, not render partially.
		sum := sha256.Sum256([]byte(q.Text))
		if !bytes.Equal(sum[:], q.TextSHA256) {
			return RecapPage{}, fmt.Errorf("%w: stored hash of quote %d does not match its text",
				ErrProvenanceMismatch, q.ID)
		}
		quotes = append(quotes, q)
	}
	if err := rows.Err(); err != nil {
		return RecapPage{}, fmt.Errorf("reading quotes of recap %d: %w", recap.ID, err)
	}

	return RecapPage{Recap: recap, Channel: ch, Quotes: quotes}, nil
}

// recapUpdateFailure turns a zero-row update into a specific error rather than
// a shrug.
func recapUpdateFailure(ctx context.Context, db *DB, recapID int64, what string) error {
	var state string
	err := db.pool.QueryRow(ctx, `SELECT state FROM recaps WHERE id = $1`, recapID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("reading recap %d: %w", recapID, err)
	}
	return fmt.Errorf("store: cannot %s recap %d in state %q", what, recapID, state)
}
