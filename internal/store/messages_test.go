package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/gurpreetsingh/afterglow/internal/ingest/bmiss"
)

// loadFixtureRun parses one recorded capture file. Every test in this package
// runs against these and never against a live stream.
func loadFixtureRun(t *testing.T, name string) bmiss.Run {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "bmiss", "runs", name+".jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening fixture %s: %v", name, err)
	}
	defer f.Close()

	run, err := bmiss.Parse(f)
	if err != nil {
		t.Fatalf("parsing fixture %s: %v", name, err)
	}
	return run
}

// ingestFixture runs one capture file through the store the way the real
// ingester will: resolve the session, then insert the run's messages.
func ingestFixture(t *testing.T, db *DB, ch Channel, name string) (Session, InsertResult) {
	t.Helper()
	ctx := context.Background()

	run := loadFixtureRun(t, name)
	s, _, err := db.ResolveSession(ctx, ch.ID, "", run.Header.At)
	if err != nil {
		t.Fatalf("resolving session for %s: %v", name, err)
	}
	res, err := db.InsertMessages(ctx, s, run.Messages)
	if err != nil {
		t.Fatalf("inserting %s: %v", name, err)
	}
	return s, res
}

// TestDedupeScopeSurvivesASessionLearningItsWireID.
//
// ResolveSession accepts an empty source id and attachToSession COALESCEs one
// in later, which is exactly what a source that learns its stream id mid-stream
// does. If the dedupe namespace moved with it, re-ingesting the same bytes
// would insert them a second time and inflate the author's relationship weight
// off duplicated rows -- the one property the contract promises is preserved.
func TestDedupeScopeSurvivesASessionLearningItsWireID(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	say := func(handle, text string, at time.Time) ingest.Message {
		return ingest.Message{
			Platform:         ingest.PlatformBmiss,
			AuthorHandle:     handle,
			AuthorKey:        ingest.AuthorKey(handle),
			HandleConfidence: ingest.HandleExact,
			Text:             text,
			Kind:             ingest.KindChat,
			TextSource:       ingest.TextFromNode,
			SentAt:           at,
			CapturedAt:       at,
		}
	}
	msgs := []ingest.Message{
		say("kai_wr", "that run was unreal", baseTime),
		say("mira", "you sounded happier tonight", baseTime.Add(time.Minute)),
		say("dee", "see you sunday", baseTime.Add(2*time.Minute)),
	}

	// Opened with no wire id at all.
	session, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}
	if _, err := db.InsertMessages(ctx, session, msgs); err != nil {
		t.Fatalf("first ingest: %v", err)
	}

	// Ten minutes later, inside the gap, the same stream arrives with an id.
	withID, _, err := db.ResolveSession(ctx, ch.ID, "bmiss:room_a:2026-09-08", baseTime.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("re-resolving session: %v", err)
	}
	if withID.ID != session.ID {
		t.Fatalf("the run attached to session %d, not %d; this test is not exercising the COALESCE",
			withID.ID, session.ID)
	}
	if withID.SourceSessionID == "" {
		t.Fatal("the session did not learn its wire id; this test is not exercising the COALESCE")
	}

	res, err := db.InsertMessages(ctx, withID, msgs)
	if err != nil {
		t.Fatalf("re-ingest: %v", err)
	}
	if res.Inserted != 0 || res.Duplicates != len(msgs) {
		t.Errorf("re-ingest inserted %d and deduped %d, want 0 and %d",
			res.Inserted, res.Duplicates, len(msgs))
	}

	log, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	if len(log) != len(msgs) {
		t.Errorf("%d rows in the session, want %d", len(log), len(msgs))
	}
}

// snapshotSession renders every stored byte of a session that a re-ingest could
// plausibly disturb, so two snapshots can be compared as one string.
func snapshotSession(t *testing.T, db *DB, sessionID int64) string {
	t.Helper()
	ctx := context.Background()

	rows, err := db.pool.Query(ctx, `
		SELECT id, encode(dedupe_key, 'hex'), author_handle, author_key, text, kind,
		       sent_at, captured_at, capture_ordinal, seq, expires_at
		FROM messages WHERE session_id = $1 ORDER BY id`, sessionID)
	if err != nil {
		t.Fatalf("snapshotting messages: %v", err)
	}
	defer rows.Close()

	var b strings.Builder
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			t.Fatalf("snapshotting messages: %v", err)
		}
		for _, v := range vals {
			b.WriteString(sprint(v) + "\x1f")
		}
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("snapshotting messages: %v", err)
	}

	var messageCount int
	var lastEventAt, timingQuality string
	if err := db.pool.QueryRow(ctx, `
		SELECT message_count, last_event_at::text, timing_quality
		FROM sessions WHERE id = $1`, sessionID).Scan(&messageCount, &lastEventAt, &timingQuality); err != nil {
		t.Fatalf("snapshotting session: %v", err)
	}
	b.WriteString(sprint(messageCount) + " " + lastEventAt + " " + timingQuality + "\n")

	presence, err := db.pool.Query(ctx, `
		SELECT author_key, display_handle, message_count, first_at, last_at, expires_at
		FROM author_sessions WHERE session_id = $1 ORDER BY author_key`, sessionID)
	if err != nil {
		t.Fatalf("snapshotting presence: %v", err)
	}
	defer presence.Close()
	for presence.Next() {
		vals, err := presence.Values()
		if err != nil {
			t.Fatalf("snapshotting presence: %v", err)
		}
		for _, v := range vals {
			b.WriteString(sprint(v) + "\x1f")
		}
		b.WriteByte('\n')
	}
	if err := presence.Err(); err != nil {
		t.Fatalf("snapshotting presence: %v", err)
	}
	return b.String()
}

func sprint(v any) string { return fmt.Sprintf("%v", v) }

// TestReingestingACaptureChangesNothing is the most important assertion in this
// package.
//
// Bmiss capture is scroll-and-dump: every pass re-emits messages it has already
// seen, and the ingest directory is re-run whenever anything is fixed. If a
// second read of the same chat inserts or rewrites anything, the overlap floods
// the prefilter, the token budget blows by roughly thirty times, and a
// published recap can find its quoted text changed underneath it.
func TestReingestingACaptureChangesNothing(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, first := ingestFixture(t, db, ch, "session-01-baseline")
	if first.Inserted != 18 || first.Duplicates != 0 {
		t.Fatalf("first ingest inserted %d / %d duplicates, want 18 / 0",
			first.Inserted, first.Duplicates)
	}
	before := snapshotSession(t, db, session.ID)

	// The same messages again, as a second capture run of the same session.
	again, second := ingestFixture(t, db, ch, "session-01-baseline")
	if again.ID != session.ID {
		t.Fatalf("the second run opened session %d, want %d", again.ID, session.ID)
	}
	if second.Inserted != 0 {
		t.Errorf("re-ingest inserted %d rows, want 0", second.Inserted)
	}
	if second.Duplicates != 18 {
		t.Errorf("re-ingest reported %d duplicates, want 18", second.Duplicates)
	}
	if after := snapshotSession(t, db, session.ID); after != before {
		t.Errorf("re-ingest mutated stored rows.\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// And once more from the fixture that exists for exactly this: the same
	// messages published under a different run_id.
	third, res := ingestFixture(t, db, ch, "session-03-reingest-identical")
	if third.ID != session.ID {
		t.Fatalf("the re-ingest fixture opened session %d, want %d", third.ID, session.ID)
	}
	if res.Inserted != 0 || res.Duplicates != 18 {
		t.Errorf("a new run_id over identical messages inserted %d / %d duplicates, want 0 / 18",
			res.Inserted, res.Duplicates)
	}
	if after := snapshotSession(t, db, session.ID); after != before {
		t.Errorf("a new run_id mutated stored rows.\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// The presence rows are aggregated from what is stored, so they must not
	// have drifted either.
	var authors, credited int
	if err := db.pool.QueryRow(ctx, `
		SELECT count(*), coalesce(sum(message_count), 0)
		FROM author_sessions WHERE session_id = $1`, session.ID).Scan(&authors, &credited); err != nil {
		t.Fatalf("reading presence: %v", err)
	}
	if authors != 6 || credited != 18 {
		t.Errorf("presence = %d authors / %d messages, want 6 / 18", authors, credited)
	}
}

// The dedupe key is session-scoped, so the same words on a different night are
// a different message. Collapsing them would silently delete a returning
// viewer's words — the worst failure this table can have.
func TestIdenticalTextOnAnotherNightAllInserts(t *testing.T) {
	db := migratedDB(t)
	ch := seedChannel(t, db, "anaya")

	first, _ := ingestFixture(t, db, ch, "session-01-baseline")
	second, res := ingestFixture(t, db, ch, "session-04-after-gap")

	if second.ID == first.ID {
		t.Fatalf("the next night was stitched into the previous session")
	}
	if res.Inserted != 4 {
		t.Errorf("the next night inserted %d rows, want all 4", res.Inserted)
	}
}

// A Bmiss session has no per-message send time, so it is approximate and the
// page must not render "peak moment" or "the turn" from a guess. InsertMessages
// sets the flag itself so no caller can forget.
func TestInsertMessagesMarksTimingApproximate(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")

	var quality string
	if err := db.pool.QueryRow(ctx,
		`SELECT timing_quality FROM sessions WHERE id = $1`, session.ID).Scan(&quality); err != nil {
		t.Fatalf("reading timing quality: %v", err)
	}
	if quality != "approximate" {
		t.Errorf("timing_quality = %q, want %q", quality, "approximate")
	}
}

func TestSessionLogExcludesOptedOutAuthors(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")

	if err := db.AddOptOut(ctx, "bmiss", "mira.hh", nil, "asked"); err != nil {
		t.Fatalf("recording opt-out: %v", err)
	}

	log, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading session log: %v", err)
	}
	if len(log) != 14 {
		t.Errorf("%d messages in the log, want 14 with mira.hh's four removed", len(log))
	}
	for _, m := range log {
		if m.AuthorKey == "mira.hh" {
			t.Fatalf("an opted-out author is still in the log: %q", m.Text)
		}
	}

	// Capture order, which is what the prefilter reads.
	for i := 1; i < len(log); i++ {
		if log[i-1].Seq > log[i].Seq {
			t.Fatalf("session log is out of capture order at %d", i)
		}
	}
}

// Only speech is quotable. A gift line reading "sent a Rocket" was written by
// the app, and a row sourced from a content description is the same failure in
// a subtler form.
func TestRecapCandidatesAreOnlyQuotableSpeech(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, res := ingestFixture(t, db, ch, "session-10-system-noise")
	if res.Inserted != 7 {
		t.Fatalf("inserted %d rows, want all 7 — join and gift rows are attendance evidence", res.Inserted)
	}

	candidates, err := db.RecapCandidates(ctx, session.ID, 1)
	if err != nil {
		t.Fatalf("reading candidates: %v", err)
	}
	if len(candidates) != 1 {
		var got []string
		for _, m := range candidates {
			got = append(got, m.AuthorHandle+": "+m.Text)
		}
		t.Fatalf("%d candidates (%v), want only dee_'s line", len(candidates), got)
	}
	if candidates[0].AuthorHandle != "dee_" {
		t.Errorf("candidate is %q, want dee_", candidates[0].AuthorHandle)
	}
	if !candidates[0].Quotable() {
		t.Errorf("a candidate that Quotable() refuses got through the SQL filter")
	}
}

func TestRecapCandidatesApplyTheAuthorThreshold(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")

	all, err := db.RecapCandidates(ctx, session.ID, 1)
	if err != nil {
		t.Fatalf("reading candidates: %v", err)
	}
	if len(all) != 18 {
		t.Errorf("%d candidates at a threshold of 1, want 18", len(all))
	}

	// kai_wr said five things, mira.hh four, tobi_09 and sunnn three each;
	// dee_ said two and quietone one.
	regulars, err := db.RecapCandidates(ctx, session.ID, 3)
	if err != nil {
		t.Fatalf("reading candidates: %v", err)
	}
	if len(regulars) != 15 {
		t.Errorf("%d candidates at a threshold of 3, want 15", len(regulars))
	}
	for _, m := range regulars {
		if m.AuthorKey == "quietone" {
			t.Errorf("a one-message author survived a threshold of 3")
		}
	}
}

func TestMessageByID(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")
	log, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}

	got, err := db.MessageByID(ctx, log[0].ID)
	if err != nil {
		t.Fatalf("reading message: %v", err)
	}
	if got.Text != log[0].Text || got.Platform != ingest.PlatformBmiss {
		t.Errorf("got %+v, want the same bytes back", got)
	}
	if _, err := db.MessageByID(ctx, 999999); err == nil {
		t.Error("a missing message returned no error")
	}
}
