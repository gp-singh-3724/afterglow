package store

import (
	"context"
	"testing"
)

func TestOptOutScopes(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	one := seedChannel(t, db, "anaya")
	two := seedChannel(t, db, "other")

	if err := db.AddOptOut(ctx, "bmiss", "kai_wr", &one.ID, "asked in this room"); err != nil {
		t.Fatalf("recording channel opt-out: %v", err)
	}

	here, err := db.IsOptedOut(ctx, "bmiss", "kai_wr", one.ID)
	if err != nil {
		t.Fatalf("checking opt-out: %v", err)
	}
	elsewhere, err := db.IsOptedOut(ctx, "bmiss", "kai_wr", two.ID)
	if err != nil {
		t.Fatalf("checking opt-out: %v", err)
	}
	if !here || elsewhere {
		t.Errorf("channel opt-out applied here=%v elsewhere=%v, want true/false", here, elsewhere)
	}

	if err := db.AddOptOut(ctx, "bmiss", "kai_wr", nil, "asked everywhere"); err != nil {
		t.Fatalf("recording global opt-out: %v", err)
	}
	elsewhere, err = db.IsOptedOut(ctx, "bmiss", "kai_wr", two.ID)
	if err != nil {
		t.Fatalf("checking opt-out: %v", err)
	}
	if !elsewhere {
		t.Error("a global opt-out did not apply to a second channel")
	}

	// Asking twice to be left alone is not an error.
	if err := db.AddOptOut(ctx, "bmiss", "kai_wr", nil, "asked again"); err != nil {
		t.Errorf("re-filing an opt-out failed: %v", err)
	}
}

// An opt-out filed from a displayed handle has to match the rows stored under
// the normalised key, or the request quietly does nothing.
func TestOptOutNormalisesTheHandle(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	if err := db.AddOptOut(ctx, "bmiss", "  Mira.HH ", nil, "asked"); err != nil {
		t.Fatalf("recording opt-out: %v", err)
	}
	out, err := db.IsOptedOut(ctx, "bmiss", "mira.hh", ch.ID)
	if err != nil {
		t.Fatalf("checking opt-out: %v", err)
	}
	if !out {
		t.Error("an opt-out filed from a displayed handle did not match the stored key")
	}
	if err := db.AddOptOut(ctx, "bmiss", "   ", nil, ""); err == nil {
		t.Error("an empty author key was accepted")
	}
}

// TestForgetAuthorErasesWhatItCanAndSaysWhatItCannot.
//
// A message a published recap quotes cannot be deleted — the schema forbids it,
// so that retention cannot destroy a page's ability to prove what it is
// quoting. Erasure therefore yanks the quote, which stops it rendering
// anywhere, and reports the retained row rather than pretending it is gone.
func TestForgetAuthorErasesWhatItCanAndSaysWhatItCannot(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, log := seedRecap(t, db, ch)
	mira := log[10]    // "honestly you sounded so much happier tonight..."
	someone := log[11] // quietone's line, which must survive untouched
	if mira.AuthorKey != "mira.hh" {
		t.Fatalf("fixture drifted: log[10] is %q", mira.AuthorKey)
	}

	if err := db.SaveRecap(ctx, recap, []RecapQuote{
		quoteOf(mira, "message_of_the_night", 0),
		quoteOf(someone, "wall", 0),
	}); err != nil {
		t.Fatalf("saving recap: %v", err)
	}
	if err := db.ApproveRecap(ctx, recap.ID); err != nil {
		t.Fatalf("approving: %v", err)
	}

	res, err := db.ForgetAuthor(ctx, "bmiss", "mira.hh")
	if err != nil {
		t.Fatalf("forgetting author: %v", err)
	}
	if res.QuotesYanked != 1 {
		t.Errorf("%d quotes yanked, want 1", res.QuotesYanked)
	}
	if res.MessagesDeleted != 3 || res.MessagesRetained != 1 {
		t.Errorf("%d messages deleted and %d retained, want 3 and 1",
			res.MessagesDeleted, res.MessagesRetained)
	}
	if res.PresenceRowsDeleted != 1 {
		t.Errorf("%d presence rows deleted, want 1", res.PresenceRowsDeleted)
	}

	optedOut, err := db.IsOptedOut(ctx, "bmiss", "mira.hh", ch.ID)
	if err != nil {
		t.Fatalf("checking opt-out: %v", err)
	}
	if !optedOut {
		t.Error("forgetting an author did not opt them out")
	}

	page, err := db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal)
	if err != nil {
		t.Fatalf("reading page: %v", err)
	}
	if len(page.Quotes) != 1 || page.Quotes[0].AuthorKey != someone.AuthorKey {
		t.Errorf("page still shows %+v, want only %q", page.Quotes, someone.AuthorKey)
	}

	if _, err := db.ForgetAuthor(ctx, "bmiss", " "); err == nil {
		t.Error("forgetting a blank handle was accepted")
	}
}
