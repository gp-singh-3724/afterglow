package store

import (
	"context"
	"errors"
	"testing"
)

// TestAuthorHistoryStopsAtTheSessionBeingScored is what keeps a recap stable.
//
// Scoring must not count tonight towards "who is a regular", and excluding the
// target session is also what stops the same recap ranking differently when it
// is regenerated a week and three streams later.
func TestAuthorHistoryStopsAtTheSessionBeingScored(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	firstNight, _ := ingestFixture(t, db, ch, "session-01-baseline")
	secondNight, _ := ingestFixture(t, db, ch, "session-04-after-gap")

	ordinal, total, err := db.SessionOrdinal(ctx, ch.ID, secondNight.ID)
	if err != nil {
		t.Fatalf("reading session ordinal: %v", err)
	}
	if ordinal != 2 || total != 2 {
		t.Fatalf("second night is session %d of %d, want 2 of 2", ordinal, total)
	}

	history, err := db.AuthorHistory(ctx, ch.ID, ordinal)
	if err != nil {
		t.Fatalf("reading author history: %v", err)
	}
	if len(history) != 6 {
		t.Fatalf("%d presence rows before session 2, want the 6 authors of night one", len(history))
	}
	for _, a := range history {
		if a.SessionID != firstNight.ID {
			t.Errorf("history contains session %d, which is not earlier than the scored one", a.SessionID)
		}
		if a.SessionOrdinal != 1 {
			t.Errorf("session ordinal %d in history, want 1", a.SessionOrdinal)
		}
	}

	// Nothing precedes the first stream, and a first recap must cope with that
	// rather than treat everyone as a returning regular.
	none, err := db.AuthorHistory(ctx, ch.ID, 1)
	if err != nil {
		t.Fatalf("reading history before the first session: %v", err)
	}
	if len(none) != 0 {
		t.Errorf("%d presence rows before the first session, want none", len(none))
	}
}

func TestAuthorHistoryCarriesPresenceAndNoWords(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	ingestFixture(t, db, ch, "session-01-baseline")
	ingestFixture(t, db, ch, "session-04-after-gap")

	history, err := db.AuthorHistory(ctx, ch.ID, 2)
	if err != nil {
		t.Fatalf("reading author history: %v", err)
	}

	counts := map[string]int{}
	for _, a := range history {
		counts[a.AuthorKey] = a.MessageCount
		if a.DisplayHandle == "" {
			t.Errorf("presence row for %q has no display handle", a.AuthorKey)
		}
		if a.FirstAt.IsZero() {
			t.Errorf("presence row for %q has no first_at", a.AuthorKey)
		}
	}
	if counts["kai_wr"] != 5 {
		t.Errorf("kai_wr credited with %d messages on night one, want 5", counts["kai_wr"])
	}
	if counts["quietone"] != 1 {
		t.Errorf("quietone credited with %d messages, want 1", counts["quietone"])
	}
}

// TestSessionAttendanceCountsTheRoomNotTheCandidateSet.
//
// The presence roll-up is the population "N people in chat" is a claim about.
// RecapCandidates thresholds by message count so the model has less to read;
// counting attendance from that set under-reports the room.
func TestSessionAttendanceCountsTheRoomNotTheCandidateSet(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")

	attendance, err := db.SessionAttendance(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading attendance: %v", err)
	}
	if len(attendance) == 0 {
		t.Fatal("nobody was recorded as present")
	}

	candidates, err := db.RecapCandidates(ctx, session.ID, 2)
	if err != nil {
		t.Fatalf("reading candidates: %v", err)
	}
	inCandidates := map[string]bool{}
	for _, m := range candidates {
		inCandidates[m.AuthorKey] = true
	}
	if len(inCandidates) >= len(attendance) {
		t.Fatalf("the candidate floor removed nobody (%d authors of %d present); this fixture cannot show the difference",
			len(inCandidates), len(attendance))
	}

	for _, a := range attendance {
		if a.SessionID != session.ID {
			t.Errorf("attendance row for session %d", a.SessionID)
		}
		if a.MessageCount == 0 {
			t.Errorf("%q is present with no messages", a.AuthorKey)
		}
	}

	// The registry has to reach here too: the same rows decide who is named.
	if err := db.AddOptOut(ctx, "bmiss", attendance[0].AuthorKey, nil, "asked"); err != nil {
		t.Fatalf("recording opt-out: %v", err)
	}
	after, err := db.SessionAttendance(ctx, session.ID)
	if err != nil {
		t.Fatalf("re-reading attendance: %v", err)
	}
	if len(after) != len(attendance)-1 {
		t.Errorf("%d present after an opt-out, want %d", len(after), len(attendance)-1)
	}
	for _, a := range after {
		if a.AuthorKey == attendance[0].AuthorKey {
			t.Error("an opted-out handle is still counted as present")
		}
	}
}

func TestSessionOrdinalOfAnUnknownSession(t *testing.T) {
	db := migratedDB(t)
	ch := seedChannel(t, db, "anaya")

	if _, _, err := db.SessionOrdinal(context.Background(), ch.ID, 999999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown session returned %v, want ErrNotFound", err)
	}
}
