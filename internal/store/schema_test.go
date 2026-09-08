package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// seedQuotedMessage builds the minimum graph needed to have one message that a
// recap quotes: channel -> session -> message -> recap -> recap_quote.
func seedQuotedMessage(t *testing.T, db *DB) (messageID int64) {
	t.Helper()

	var channelID, sessionID, recapID int64
	now := time.Now().UTC()

	mustScan(t, db, &channelID, `
		INSERT INTO channels (platform, platform_channel_id, display_name, slug)
		VALUES ('bmiss', 'room_1', 'Anaya', 'anaya') RETURNING id`)

	mustScan(t, db, &sessionID, `
		INSERT INTO sessions (channel_id, started_at, last_event_at, local_date, timing_quality)
		VALUES ($1, $2, $2, $3, 'approximate') RETURNING id`, channelID, now, now.Format("2006-01-02"))

	mustScan(t, db, &messageID, `
		INSERT INTO messages (
			channel_id, session_id, dedupe_key, author_handle, author_key, text,
			sent_at, sent_at_exact, captured_at, seq, expires_at)
		VALUES ($1, $2, $3, 'kai_wr', 'kai_wr', 'you sounded happier tonight',
			$4, false, $4, 1, $4) RETURNING id`,
		channelID, sessionID, make([]byte, 16), now)

	mustScan(t, db, &recapID, `
		INSERT INTO recaps (channel_id, session_id, local_date)
		VALUES ($1, $2, $3) RETURNING id`, channelID, sessionID, now.Format("2006-01-02"))

	var quoteID int64
	mustScan(t, db, &quoteID, `
		INSERT INTO recap_quotes (
			recap_id, message_id, slot, rank, author_handle, author_key, text,
			text_sha256, sent_at)
		VALUES ($1, $2, 'message_of_the_night', 0, 'kai_wr', 'kai_wr',
			'you sounded happier tonight', $3, $4) RETURNING id`,
		recapID, messageID, make([]byte, 32), now)

	return messageID
}

// TestQuotedMessageCannotBeDeleted is the schema-level half of the
// retention-versus-provenance reconciliation.
//
// CLAUDE.md wants short retention on raw chat and also wants every quote
// traceable to a real message. Those conflict the moment the prune runs. The
// Go prune query excludes quoted messages, but a query is something a future
// change can forget; the RESTRICT below is what makes forgetting impossible.
func TestQuotedMessageCannotBeDeleted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	messageID := seedQuotedMessage(t, db)

	_, err := db.pool.Exec(ctx, `DELETE FROM messages WHERE id = $1`, messageID)
	if err == nil {
		t.Fatal("a quoted message was deletable — retention would silently destroy a " +
			"published recap's ability to prove what it is quoting")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "foreign key") {
		t.Errorf("expected a foreign key violation, got: %v", err)
	}
}

// TestUnquotedMessageIsDeletable is the other half: retention must still work.
// A guarantee that blocked every delete would be a different bug.
func TestUnquotedMessageIsDeletable(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var channelID, sessionID, messageID int64
	now := time.Now().UTC()

	mustScan(t, db, &channelID, `
		INSERT INTO channels (platform, platform_channel_id, display_name, slug)
		VALUES ('bmiss', 'room_2', 'Anaya', 'anaya2') RETURNING id`)
	mustScan(t, db, &sessionID, `
		INSERT INTO sessions (channel_id, started_at, last_event_at, local_date)
		VALUES ($1, $2, $2, $3) RETURNING id`, channelID, now, now.Format("2006-01-02"))
	mustScan(t, db, &messageID, `
		INSERT INTO messages (
			channel_id, session_id, dedupe_key, author_handle, author_key, text,
			sent_at, sent_at_exact, captured_at, seq, expires_at)
		VALUES ($1, $2, $3, 'passerby', 'passerby', 'gg', $4, false, $4, 1, $4)
		RETURNING id`, channelID, sessionID, make([]byte, 16), now)

	if _, err := db.pool.Exec(ctx, `DELETE FROM messages WHERE id = $1`, messageID); err != nil {
		t.Fatalf("an unquoted message must prune normally: %v", err)
	}
}

// TestDedupeKeyIsUniquePerSession pins the constraint that makes re-ingest a
// no-op. Without it, every scroll pass would re-insert the whole visible log.
func TestDedupeKeyIsUniquePerSession(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var channelID, sessionA, sessionB int64
	now := time.Now().UTC()
	key := []byte("0123456789abcdef")

	mustScan(t, db, &channelID, `
		INSERT INTO channels (platform, platform_channel_id, display_name, slug)
		VALUES ('bmiss', 'room_3', 'Anaya', 'anaya3') RETURNING id`)
	mustScan(t, db, &sessionA, `
		INSERT INTO sessions (channel_id, started_at, last_event_at, local_date)
		VALUES ($1, $2, $2, $3) RETURNING id`, channelID, now, now.Format("2006-01-02"))
	mustScan(t, db, &sessionB, `
		INSERT INTO sessions (channel_id, started_at, last_event_at, local_date)
		VALUES ($1, $2, $2, $3) RETURNING id`, channelID, now.Add(24*time.Hour),
		now.Add(24*time.Hour).Format("2006-01-02"))

	insert := `
		INSERT INTO messages (
			channel_id, session_id, dedupe_key, author_handle, author_key, text,
			sent_at, sent_at_exact, captured_at, seq, expires_at)
		VALUES ($1, $2, $3, 'kai', 'kai', 'gg', $4, false, $4, 1, $4)`

	if _, err := db.pool.Exec(ctx, insert, channelID, sessionA, key, now); err != nil {
		t.Fatalf("first insert: %v", err)
	}

	// The same key in the same session is the same message, seen again.
	_, err := db.pool.Exec(ctx, insert, channelID, sessionA, key, now)
	if err == nil {
		t.Error("re-inserting the same key in the same session must violate the unique " +
			"constraint — this is what makes re-ingest a no-op")
	}

	// The same key on a different night is a different message. Saying "gg" on
	// Tuesday and again on Wednesday is two real messages, and collapsing them
	// would silently delete a returning viewer's words.
	if _, err := db.pool.Exec(ctx, insert, channelID, sessionB, key, now); err != nil {
		t.Errorf("the same text in a different session must insert: %v", err)
	}
}

// TestRecapsDefaultToPending pins the approval gate. A recap must not be
// reachable at its URL until a human has read it.
func TestRecapsDefaultToPending(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var channelID, sessionID int64
	var state, visibility string
	now := time.Now().UTC()

	mustScan(t, db, &channelID, `
		INSERT INTO channels (platform, platform_channel_id, display_name, slug)
		VALUES ('bmiss', 'room_4', 'Anaya', 'anaya4') RETURNING id`)
	mustScan(t, db, &sessionID, `
		INSERT INTO sessions (channel_id, started_at, last_event_at, local_date)
		VALUES ($1, $2, $2, $3) RETURNING id`, channelID, now, now.Format("2006-01-02"))

	err := db.pool.QueryRow(ctx, `
		INSERT INTO recaps (channel_id, session_id, local_date)
		VALUES ($1, $2, $3) RETURNING state, visibility`,
		channelID, sessionID, now.Format("2006-01-02")).Scan(&state, &visibility)
	if err != nil {
		t.Fatalf("inserting recap: %v", err)
	}

	if state != "pending" {
		t.Errorf("new recap state = %q, want %q — a recap must be unreachable until approved",
			state, "pending")
	}
	if visibility != "unlisted" {
		t.Errorf("new recap visibility = %q, want %q — viewers never agreed to a public page",
			visibility, "unlisted")
	}
}

func mustScan(t *testing.T, db *DB, dst any, sql string, args ...any) {
	t.Helper()
	if err := db.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
		t.Fatalf("seeding (%s): %v", strings.Fields(sql)[1], err)
	}
}
