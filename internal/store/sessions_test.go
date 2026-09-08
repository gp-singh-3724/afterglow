package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// baseTime is a fixed instant so session tests never depend on the wall clock.
var baseTime = time.Date(2026, 9, 8, 19, 30, 0, 0, time.UTC)

// TestResolveSessionStitchesWithinTheGap is session stitching: a reconnect, an
// emulator restart or a second scroll pass is one stream, not two half recaps.
func TestResolveSessionStitchesWithinTheGap(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya") // 45 minute gap

	first, ordinal, err := db.ResolveSession(ctx, ch.ID, "", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}
	if ordinal != 1 {
		t.Errorf("first capture run got ordinal %d, want 1", ordinal)
	}

	second, ordinal, err := db.ResolveSession(ctx, ch.ID, "", baseTime.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("a run 30m into a 45m gap opened session %d, want %d", second.ID, first.ID)
	}
	if ordinal != 2 {
		t.Errorf("second capture run got ordinal %d, want 2", ordinal)
	}
	if !second.LastEventAt.Equal(baseTime.Add(30 * time.Minute)) {
		t.Errorf("last_event_at = %v, want it bumped to the new observation", second.LastEventAt)
	}

	// A pass that reaches backwards in time still belongs to the session, and
	// must not drag last_event_at backwards with it.
	third, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("backwards run: %v", err)
	}
	if third.ID != first.ID {
		t.Errorf("a backwards-reaching pass opened a new session")
	}
	if !third.LastEventAt.Equal(baseTime.Add(30 * time.Minute)) {
		t.Errorf("last_event_at moved backwards to %v", third.LastEventAt)
	}
}

// TestResolveSessionGapBoundary pins the edge, because "roughly 45 minutes" is
// the difference between one recap and two.
func TestResolveSessionGapBoundary(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	first, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}

	onTheGap, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime.Add(45*time.Minute))
	if err != nil {
		t.Fatalf("resolving at the gap: %v", err)
	}
	if onTheGap.ID != first.ID {
		t.Errorf("an observation exactly one gap later opened a new session")
	}

	past := onTheGap.LastEventAt.Add(45*time.Minute + time.Second)
	beyond, ordinal, err := db.ResolveSession(ctx, ch.ID, "", past)
	if err != nil {
		t.Fatalf("resolving past the gap: %v", err)
	}
	if beyond.ID == first.ID {
		t.Errorf("an observation past the gap stayed in session %d", first.ID)
	}
	if ordinal != 1 {
		t.Errorf("a new session started at ordinal %d, want 1", ordinal)
	}
	if beyond.LocalDate.Format("2006-01-02") != "2026-09-09" {
		// 20:15 UTC is 01:45 the next day in Asia/Kolkata, and the URL has to
		// read as her date.
		t.Errorf("local_date = %s, want the channel's local date 2026-09-09",
			beyond.LocalDate.Format("2006-01-02"))
	}
}

// A platform that supplies its own stream id is believed over the clock.
func TestResolveSessionFollowsThePlatformStreamID(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "streamer")

	first, _, err := db.ResolveSession(ctx, ch.ID, "stream-1", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}

	// Days later, the same stream id is still the same stream.
	again, ordinal, err := db.ResolveSession(ctx, ch.ID, "stream-1", baseTime.Add(72*time.Hour))
	if err != nil {
		t.Fatalf("resolving by stream id: %v", err)
	}
	if again.ID != first.ID {
		t.Errorf("the same stream id resolved to session %d, want %d", again.ID, first.ID)
	}
	if ordinal != 2 {
		t.Errorf("ordinal %d, want 2", ordinal)
	}

	// A different stream id inside the gap is a restart, not a reconnect.
	other, _, err := db.ResolveSession(ctx, ch.ID, "stream-2", again.LastEventAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("resolving a second stream id: %v", err)
	}
	if other.ID == first.ID {
		t.Errorf("two different stream ids collapsed into one session")
	}
}

// TestSweepIdleSessionsClosesACrashedCapture is how a capture that died without
// writing a run_end still produces a recap. Two hours of chat that cannot be
// recovered any other way must not sit in a session that never closes.
func TestSweepIdleSessionsClosesACrashedCapture(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	crashed, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}
	live, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("opening a second session: %v", err)
	}

	// Ten minutes after the live session's last event: one gap has elapsed for
	// the crashed session and not for the live one.
	swept, err := db.SweepIdleSessions(ctx, baseTime.Add(3*time.Hour+10*time.Minute))
	if err != nil {
		t.Fatalf("sweeping: %v", err)
	}
	if swept != 1 {
		t.Fatalf("swept %d sessions, want 1", swept)
	}

	due, err := db.SessionsAwaitingRecap(ctx, 10)
	if err != nil {
		t.Fatalf("listing sessions awaiting recap: %v", err)
	}
	if len(due) != 1 || due[0].ID != crashed.ID {
		t.Fatalf("sessions awaiting recap = %+v, want just the crashed session %d", due, crashed.ID)
	}
	if !due[0].EndedAt.Equal(baseTime) {
		t.Errorf("ended_at = %v, want the last event at %v — the sweep must not invent an end time",
			due[0].EndedAt, baseTime)
	}

	var state string
	if err := db.pool.QueryRow(ctx, `SELECT state FROM sessions WHERE id = $1`, live.ID).Scan(&state); err != nil {
		t.Fatalf("reading the live session: %v", err)
	}
	if state != "open" {
		t.Errorf("the live session was swept too (state %q)", state)
	}
}

func TestSessionsAwaitingRecapSkipsSessionsThatHaveOne(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	s, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}
	if err := db.CloseSession(ctx, s.ID, baseTime.Add(time.Hour), "run_end_record"); err != nil {
		t.Fatalf("closing session: %v", err)
	}

	due, err := db.SessionsAwaitingRecap(ctx, 10)
	if err != nil {
		t.Fatalf("listing: %v", err)
	}
	if len(due) != 1 {
		t.Fatalf("%d sessions awaiting recap, want 1", len(due))
	}

	if _, err := db.BeginRecap(ctx, s.ID, baseTime, 50); err != nil {
		t.Fatalf("reserving recap: %v", err)
	}
	due, err = db.SessionsAwaitingRecap(ctx, 10)
	if err != nil {
		t.Fatalf("listing again: %v", err)
	}
	if len(due) != 0 {
		t.Errorf("%d sessions still awaiting recap after one was reserved, want 0", len(due))
	}
}

func TestCloseSessionRefusesASessionThatIsNotOpen(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	s, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}
	if err := db.CloseSession(ctx, s.ID, baseTime.Add(time.Hour), "run_end_record"); err != nil {
		t.Fatalf("closing session: %v", err)
	}

	err = db.CloseSession(ctx, s.ID, baseTime.Add(2*time.Hour), "run_end_record")
	if !errors.Is(err, ErrSessionNotOpen) {
		t.Errorf("closing a closed session returned %v, want ErrSessionNotOpen", err)
	}
	if err := db.CloseSession(ctx, 999999, baseTime, "run_end_record"); !errors.Is(err, ErrNotFound) {
		t.Errorf("closing a missing session returned %v, want ErrNotFound", err)
	}
	if err := db.CloseSession(ctx, s.ID, baseTime, ""); err == nil {
		t.Error("closing without a reason was allowed")
	}
}

// TestSessionByIDReadsBackWhatResolveSessionOpened. The ingester reports which
// session a capture file landed in, including on the re-ingest path where
// nothing was written, so a missing session has to be ErrNotFound rather than a
// zero-valued Session that reads as session 0.
func TestSessionByIDReadsBackWhatResolveSessionOpened(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	opened, _, err := db.ResolveSession(ctx, ch.ID, "bmiss:room_88214:2026-09-08", baseTime)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}

	got, err := db.SessionByID(ctx, opened.ID)
	if err != nil {
		t.Fatalf("reading session back: %v", err)
	}
	if got.ID != opened.ID || got.ChannelID != ch.ID ||
		got.SourceSessionID != "bmiss:room_88214:2026-09-08" || got.State != "open" {
		t.Errorf("read back %+v, want %+v", got, opened)
	}

	if _, err := db.SessionByID(ctx, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("reading a session that does not exist: err = %v, want ErrNotFound", err)
	}
}
