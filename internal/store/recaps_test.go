package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"
)

// today is the day recap tests reserve budget against. BeginRecap counts a
// half-open range over created_at, which is now(), so the budget window has to
// be the real day rather than the fixtures' 2026 dates.
func today() time.Time { return time.Now().UTC() }

// quoteOf builds a quote that provably matches its message. Every provenance
// test starts from a valid quote and then breaks exactly one thing.
func quoteOf(m Message, slot string, rank int) RecapQuote {
	sum := sha256.Sum256([]byte(m.Text))
	return RecapQuote{
		MessageID:      m.ID,
		Slot:           slot,
		Rank:           rank,
		AuthorHandle:   m.AuthorHandle,
		AuthorKey:      m.AuthorKey,
		Text:           m.Text,
		TextSHA256:     sum[:],
		SentAt:         m.SentAt,
		Standing:       "here for 2 of your last 2",
		HostileVerdict: "clean",
	}
}

// seedRecap ingests a night, reserves its recap and returns the log.
func seedRecap(t *testing.T, db *DB, ch Channel) (Session, Recap, []Message) {
	t.Helper()
	ctx := context.Background()

	session, _ := ingestFixture(t, db, ch, "session-01-baseline")
	log, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	recap, err := db.BeginRecap(ctx, session.ID, today(), 50)
	if err != nil {
		t.Fatalf("reserving recap: %v", err)
	}
	return session, recap, log
}

// TestBeginRecapDatesTheRecapByTheSessionNotTheClock.
//
// channels.timezone exists because the date in the URL has to read as HER date.
// A 2am stream, an idle sweep the next morning or a backfill months later must
// not stamp the generating machine's calendar day on the page -- and a backfill
// of several nights in one afternoon must not collide them all into one day's
// ordinal namespace.
func TestBeginRecapDatesTheRecapByTheSessionNotTheClock(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	// 20:30 UTC on the 8th is 02:00 on the 9th in Asia/Kolkata: the session's
	// own local date and the UTC date genuinely disagree.
	lateNight := time.Date(2026, 9, 8, 20, 30, 0, 0, time.UTC)
	first, _, err := db.ResolveSession(ctx, ch.ID, "bmiss:room_a:2026-09-09", lateNight)
	if err != nil {
		t.Fatalf("opening session: %v", err)
	}
	second, _, err := db.ResolveSession(ctx, ch.ID, "bmiss:room_a:2026-09-12",
		lateNight.Add(72*time.Hour))
	if err != nil {
		t.Fatalf("opening the second session: %v", err)
	}

	// Both recapped on one afternoon, a backfill, long after either stream.
	generatedOn := time.Date(2026, 10, 1, 15, 0, 0, 0, time.UTC)
	r1, err := db.BeginRecap(ctx, first.ID, generatedOn, 50)
	if err != nil {
		t.Fatalf("reserving the first recap: %v", err)
	}
	r2, err := db.BeginRecap(ctx, second.ID, generatedOn, 50)
	if err != nil {
		t.Fatalf("reserving the second recap: %v", err)
	}

	for _, c := range []struct {
		recap   Recap
		session Session
	}{{r1, first}, {r2, second}} {
		if !c.recap.LocalDate.Equal(c.session.LocalDate) {
			t.Errorf("recap %d is dated %s, the session it recaps is %s",
				c.recap.ID, c.recap.LocalDate.Format("2006-01-02"),
				c.session.LocalDate.Format("2006-01-02"))
		}
		if c.recap.Ordinal != 1 {
			t.Errorf("recap %d got ordinal %d; two different nights collided into one day",
				c.recap.ID, c.recap.Ordinal)
		}
	}
	if r1.LocalDate.Equal(r2.LocalDate) {
		t.Error("two streams three days apart landed on the same date")
	}
}

// TestBeginRecapEnforcesTheDailyBudget is the other half of the cost cap. The
// budget is spent at reservation time, before any model call, because money is
// spent by starting the work and not by finishing it.
func TestBeginRecapEnforcesTheDailyBudget(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	const budget = 2
	var sessions []int64
	for i := range 3 {
		s, _, err := db.ResolveSession(ctx, ch.ID, "", baseTime.Add(time.Duration(i)*24*time.Hour))
		if err != nil {
			t.Fatalf("opening session %d: %v", i, err)
		}
		sessions = append(sessions, s.ID)
	}

	for i, id := range sessions[:budget] {
		if _, err := db.BeginRecap(ctx, id, today(), budget); err != nil {
			t.Fatalf("recap %d should be within budget: %v", i, err)
		}
	}

	_, err := db.BeginRecap(ctx, sessions[budget], today(), budget)
	if !errors.Is(err, ErrRecapBudgetExhausted) {
		t.Fatalf("the recap past the budget returned %v, want ErrRecapBudgetExhausted", err)
	}

	var reserved int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM recaps`).Scan(&reserved); err != nil {
		t.Fatalf("counting recaps: %v", err)
	}
	if reserved != budget {
		t.Errorf("%d recaps reserved, want %d", reserved, budget)
	}
}

// A reservation is made once. Retrying a crashed generation must not spend a
// second slot.
func TestBeginRecapReturnsAnExistingReservation(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, first, _ := seedRecap(t, db, ch)

	second, err := db.BeginRecap(ctx, session.ID, today(), 1)
	if err != nil {
		t.Fatalf("re-reserving: %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("a second BeginRecap made recap %d, want %d", second.ID, first.ID)
	}
	if first.State != "pending" {
		t.Errorf("a new recap is %q, want pending — it must be unreachable until approved", first.State)
	}
}

func TestSaveRecapStoresAVerifiedQuote(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, log := seedRecap(t, db, ch)

	quotes := []RecapQuote{
		quoteOf(log[10], "message_of_the_night", 0),
		quoteOf(log[11], "wall", 0),
	}
	recap.Model = "claude-sonnet-5"
	recap.InputTokens = 41000
	recap.CostUSD = 0.1234
	if err := db.SaveRecap(ctx, recap, quotes); err != nil {
		t.Fatalf("saving recap: %v", err)
	}

	var state string
	var stored int
	if err := db.pool.QueryRow(ctx, `
		SELECT r.state, (SELECT count(*) FROM recap_quotes q WHERE q.recap_id = r.id)
		FROM recaps r WHERE r.id = $1`, recap.ID).Scan(&state, &stored); err != nil {
		t.Fatalf("reading recap: %v", err)
	}
	if stored != 2 {
		t.Errorf("%d quotes stored, want 2", stored)
	}
	if state != "pending" {
		t.Errorf("state is %q after saving, want pending — saving is not approving", state)
	}
}

// Every one of these breaks exactly one thing about an otherwise valid quote.
// A recap that quotes something nobody said is the one bug CLAUDE.md calls
// product-destroying, so each must store nothing at all.
func TestSaveRecapRefusesUnprovableQuotes(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, log := seedRecap(t, db, ch)
	good := quoteOf(log[10], "message_of_the_night", 0)

	cases := []struct {
		name   string
		break_ func(RecapQuote) RecapQuote
	}{
		{"text reworded", func(q RecapQuote) RecapQuote {
			q.Text = "you sounded so much happier tonight"
			sum := sha256.Sum256([]byte(q.Text))
			q.TextSHA256 = sum[:]
			return q
		}},
		{"text trimmed to fit", func(q RecapQuote) RecapQuote {
			q.Text = q.Text[:20]
			sum := sha256.Sum256([]byte(q.Text))
			q.TextSHA256 = sum[:]
			return q
		}},
		{"attributed to someone else", func(q RecapQuote) RecapQuote {
			q.AuthorHandle = "kai_wr"
			q.AuthorKey = "kai_wr"
			return q
		}},
		{"send time moved", func(q RecapQuote) RecapQuote {
			q.SentAt = q.SentAt.Add(time.Minute)
			return q
		}},
		{"hash of different text", func(q RecapQuote) RecapQuote {
			sum := sha256.Sum256([]byte("something else"))
			q.TextSHA256 = sum[:]
			return q
		}},
		{"message that does not exist", func(q RecapQuote) RecapQuote {
			q.MessageID = 999999
			return q
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := db.SaveRecap(ctx, recap, []RecapQuote{tc.break_(good)})
			if !errors.Is(err, ErrProvenanceMismatch) {
				t.Fatalf("got %v, want ErrProvenanceMismatch", err)
			}
			var stored int
			if err := db.pool.QueryRow(ctx,
				`SELECT count(*) FROM recap_quotes WHERE recap_id = $1`, recap.ID).Scan(&stored); err != nil {
				t.Fatalf("counting quotes: %v", err)
			}
			if stored != 0 {
				t.Errorf("%d quotes stored after a refused save, want none", stored)
			}
		})
	}
}

// The app wrote "sent a Rocket", not the viewer. Storing it is right; quoting
// it would put words in someone's mouth.
func TestSaveRecapRefusesAMessageNobodyTyped(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, _ := ingestFixture(t, db, ch, "session-10-system-noise")
	log, err := db.SessionLog(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	recap, err := db.BeginRecap(ctx, session.ID, today(), 50)
	if err != nil {
		t.Fatalf("reserving recap: %v", err)
	}

	for _, m := range log {
		if m.Quotable() {
			continue
		}
		err := db.SaveRecap(ctx, recap, []RecapQuote{quoteOf(m, "wall", 0)})
		if !errors.Is(err, ErrProvenanceMismatch) {
			t.Errorf("quoting %s's %s row returned %v, want ErrProvenanceMismatch",
				m.AuthorHandle, m.Kind, err)
		}
	}
}

func TestSaveRecapRefusesAnOptedOutAuthor(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, log := seedRecap(t, db, ch)
	if err := db.AddOptOut(ctx, "bmiss", log[10].AuthorKey, nil, "asked"); err != nil {
		t.Fatalf("recording opt-out: %v", err)
	}

	err := db.SaveRecap(ctx, recap, []RecapQuote{quoteOf(log[10], "message_of_the_night", 0)})
	if !errors.Is(err, ErrProvenanceMismatch) {
		t.Errorf("quoting an opted-out author returned %v, want ErrProvenanceMismatch", err)
	}
}

// A pending recap is not reachable at its URL, and that approval gate is the
// strongest guard the product has.
func TestRecapForPageNeedsApproval(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, log := seedRecap(t, db, ch)
	if err := db.SaveRecap(ctx, recap, []RecapQuote{quoteOf(log[10], "message_of_the_night", 0)}); err != nil {
		t.Fatalf("saving recap: %v", err)
	}

	_, err := db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("a pending recap rendered (%v), want ErrNotFound", err)
	}

	if err := db.ApproveRecap(ctx, recap.ID); err != nil {
		t.Fatalf("approving: %v", err)
	}
	page, err := db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal)
	if err != nil {
		t.Fatalf("reading approved recap: %v", err)
	}
	if len(page.Quotes) != 1 {
		t.Fatalf("%d quotes on the page, want 1", len(page.Quotes))
	}
	if page.Quotes[0].Text != log[10].Text {
		t.Errorf("page quote is %q, want the message byte-for-byte", page.Quotes[0].Text)
	}
	if page.Channel.Slug != "anaya" || page.Recap.State != "ready" {
		t.Errorf("page carries %+v", page.Recap)
	}

	// A failed recap goes back to being unreachable.
	if err := db.FailRecap(ctx, recap.ID, "hostile-read pass rejected everything"); err != nil {
		t.Fatalf("failing recap: %v", err)
	}
	if _, err := db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal); !errors.Is(err, ErrNotFound) {
		t.Errorf("a failed recap rendered (%v), want ErrNotFound", err)
	}
}

// Both exclusions are inline in the query, because a caller that forgets one
// publishes something it had no right to.
func TestRecapForPageDropsYankedQuotesAndOptedOutAuthors(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, log := seedRecap(t, db, ch)
	quotes := []RecapQuote{
		quoteOf(log[10], "message_of_the_night", 0),
		quoteOf(log[11], "wall", 0),
		quoteOf(log[6], "wall", 1),
	}
	if err := db.SaveRecap(ctx, recap, quotes); err != nil {
		t.Fatalf("saving recap: %v", err)
	}
	if err := db.ApproveRecap(ctx, recap.ID); err != nil {
		t.Fatalf("approving: %v", err)
	}

	page, err := db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal)
	if err != nil {
		t.Fatalf("reading page: %v", err)
	}
	if len(page.Quotes) != 3 {
		t.Fatalf("%d quotes, want 3", len(page.Quotes))
	}

	if err := db.YankQuote(ctx, page.Quotes[0].ID); err != nil {
		t.Fatalf("yanking: %v", err)
	}
	if err := db.AddOptOut(ctx, "bmiss", log[11].AuthorKey, nil, "asked"); err != nil {
		t.Fatalf("recording opt-out: %v", err)
	}

	page, err = db.RecapForPage(ctx, "bmiss", "anaya", recap.LocalDate, recap.Ordinal)
	if err != nil {
		t.Fatalf("re-reading page: %v", err)
	}
	if len(page.Quotes) != 1 {
		t.Fatalf("%d quotes after a yank and an opt-out, want 1", len(page.Quotes))
	}
	if page.Quotes[0].AuthorKey != log[6].AuthorKey {
		t.Errorf("the surviving quote is %q, want %q", page.Quotes[0].AuthorKey, log[6].AuthorKey)
	}

	// A regeneration must not resurrect the yanked quote.
	err = db.SaveRecap(ctx, recap, quotes)
	if !errors.Is(err, ErrQuoteYanked) {
		t.Errorf("re-saving a yanked quote returned %v, want ErrQuoteYanked", err)
	}
}

// TestRegenerationReusesARankAYankedQuoteIsHolding.
//
// A yanked row stays forever so the removal is auditable, and SaveRecap deletes
// only the live rows on a regeneration. The unique index therefore has to
// ignore tombstones, or the next regeneration collides on (recap_id, slot,
// rank) -- deterministically, because the ranks are always renumbered dense --
// and that recap can never be saved again. ForgetAuthor makes this the ordinary
// path: it yanks across pending recaps, and the next thing an operator does is
// regenerate.
func TestRegenerationReusesARankAYankedQuoteIsHolding(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")
	_, recap, log := seedRecap(t, db, ch)

	first := []RecapQuote{
		quoteOf(log[0], "message_of_the_night", 1),
		quoteOf(log[2], "wall", 1),
		quoteOf(log[4], "wall", 2),
		quoteOf(log[6], "wall", 3),
	}
	if err := db.SaveRecap(ctx, recap, first); err != nil {
		t.Fatalf("saving the first selection: %v", err)
	}

	var wall2 int64
	if err := db.pool.QueryRow(ctx,
		`SELECT id FROM recap_quotes WHERE recap_id = $1 AND slot = 'wall' AND rank = 2`,
		recap.ID).Scan(&wall2); err != nil {
		t.Fatalf("finding the quote to yank: %v", err)
	}
	if err := db.YankQuote(ctx, wall2); err != nil {
		t.Fatalf("yanking: %v", err)
	}

	// A different message now occupies the freed rank.
	second := []RecapQuote{
		quoteOf(log[0], "message_of_the_night", 1),
		quoteOf(log[2], "wall", 1),
		quoteOf(log[8], "wall", 2),
		quoteOf(log[6], "wall", 3),
	}
	if err := db.SaveRecap(ctx, recap, second); err != nil {
		t.Fatalf("regenerating over a yanked rank: %v", err)
	}

	var live, tombstones int
	if err := db.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE yanked_at IS NULL),
		       count(*) FILTER (WHERE yanked_at IS NOT NULL)
		FROM recap_quotes WHERE recap_id = $1`, recap.ID).Scan(&live, &tombstones); err != nil {
		t.Fatalf("counting quotes: %v", err)
	}
	if live != len(second) {
		t.Errorf("%d live quotes after regeneration, want %d", live, len(second))
	}
	if tombstones != 1 {
		t.Errorf("%d tombstones, want the yank to still be on record", tombstones)
	}
}

// TestYankedMessageIDsFeedsThePrefilter. The pipeline reads this before it
// assembles a prompt, so a removed message is never offered to the model again.
func TestYankedMessageIDsFeedsThePrefilter(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")
	session, recap, log := seedRecap(t, db, ch)

	quotes := []RecapQuote{
		quoteOf(log[0], "message_of_the_night", 1),
		quoteOf(log[2], "wall", 1),
	}
	if err := db.SaveRecap(ctx, recap, quotes); err != nil {
		t.Fatalf("saving: %v", err)
	}

	got, err := db.YankedMessageIDs(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading yanked ids: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a recap with no yanks reported %d yanked messages", len(got))
	}

	var id int64
	if err := db.pool.QueryRow(ctx,
		`SELECT id FROM recap_quotes WHERE recap_id = $1 AND message_id = $2`,
		recap.ID, log[2].ID).Scan(&id); err != nil {
		t.Fatalf("finding the quote to yank: %v", err)
	}
	if err := db.YankQuote(ctx, id); err != nil {
		t.Fatalf("yanking: %v", err)
	}

	got, err = db.YankedMessageIDs(ctx, session.ID)
	if err != nil {
		t.Fatalf("reading yanked ids: %v", err)
	}
	if !got[log[2].ID] || len(got) != 1 {
		t.Errorf("yanked ids = %v, want exactly message %d", got, log[2].ID)
	}
}

func TestSetVisibility(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	_, recap, _ := seedRecap(t, db, ch)
	if recap.Visibility != "unlisted" {
		t.Errorf("a new recap is %q, want unlisted", recap.Visibility)
	}
	if err := db.SetVisibility(ctx, recap.ID, "public"); err != nil {
		t.Fatalf("setting visibility: %v", err)
	}
	if err := db.SetVisibility(ctx, recap.ID, "everywhere"); err == nil {
		t.Error("an unknown visibility was accepted")
	}
	if err := db.SetVisibility(ctx, 999999, "public"); !errors.Is(err, ErrNotFound) {
		t.Errorf("setting visibility on a missing recap returned %v, want ErrNotFound", err)
	}
}
