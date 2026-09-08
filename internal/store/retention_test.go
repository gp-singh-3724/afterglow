package store

import (
	"context"
	"testing"
	"time"
)

// TestPruneExpiredMessagesKeepsQuotedOnes is the reconciliation of the two
// rules that pull hardest against each other: short retention on raw chat, and
// every quote traceable to a real message.
//
// The quoted message survives because the query excludes it, not because the
// foreign key rescues it. Relying on the constraint would mean one quoted
// message in a batch aborted the whole statement and nothing got pruned.
func TestPruneExpiredMessagesKeepsQuotedOnes(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, recap, log := seedRecap(t, db, ch)
	quoted := log[10]
	if err := db.SaveRecap(ctx, recap, []RecapQuote{quoteOf(quoted, "message_of_the_night", 0)}); err != nil {
		t.Fatalf("saving recap: %v", err)
	}
	if err := db.ApproveRecap(ctx, recap.ID); err != nil {
		t.Fatalf("approving: %v", err)
	}

	// Long past the channel's seven-day window. A batch size below the row
	// count also proves the loop.
	pruned, err := db.PruneExpiredMessages(ctx, baseTime.Add(30*24*time.Hour), 5)
	if err != nil {
		t.Fatalf("pruning: %v", err)
	}
	if pruned != 17 {
		t.Errorf("pruned %d messages, want 17 of 18", pruned)
	}

	remaining, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != quoted.ID {
		t.Fatalf("%d messages left, want only the quoted one", len(remaining))
	}

	// The page still proves what it is quoting.
	page, err := db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal)
	if err != nil {
		t.Fatalf("reading page after the prune: %v", err)
	}
	if len(page.Quotes) != 1 || page.Quotes[0].Text != quoted.Text {
		t.Errorf("the page lost its quote to the prune: %+v", page.Quotes)
	}
}

// Nothing inside the window may go early.
func TestPruneExpiredMessagesLeavesLiveChatAlone(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")

	pruned, err := db.PruneExpiredMessages(ctx, baseTime.Add(6*24*time.Hour), 100)
	if err != nil {
		t.Fatalf("pruning: %v", err)
	}
	if pruned != 0 {
		t.Errorf("pruned %d messages six days into a seven-day window, want 0", pruned)
	}

	log, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	if len(log) != 18 {
		t.Errorf("%d messages left, want 18", len(log))
	}

	if _, err := db.PruneExpiredMessages(ctx, baseTime, 0); err == nil {
		t.Error("a batch size of zero was accepted, which would spin forever")
	}
}

// Presence runs on its own, much longer clock: "kai has been at 47 of your last
// 50" cannot survive a seven-day prune, and no Bmiss API can rebuild it.
func TestPruneExpiredPresenceRunsOnItsOwnClock(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	ingestFixture(t, db, ch, "session-01-baseline")

	// Raw chat is long gone by now; presence is not.
	if _, err := db.PruneExpiredMessages(ctx, baseTime.Add(30*24*time.Hour), 100); err != nil {
		t.Fatalf("pruning messages: %v", err)
	}
	history, err := db.AuthorHistory(ctx, ch.ID, 2)
	if err != nil {
		t.Fatalf("reading history: %v", err)
	}
	if len(history) != 6 {
		t.Fatalf("%d presence rows after the message prune, want 6", len(history))
	}

	gone, err := db.PruneExpiredPresence(ctx, baseTime.Add(400*24*time.Hour))
	if err != nil {
		t.Fatalf("pruning presence: %v", err)
	}
	if gone != 6 {
		t.Errorf("%d presence rows pruned past the year, want 6", gone)
	}
}
