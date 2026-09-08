package web

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/store"
)

// dropQuotes removes quotes from the fixture the way store.RecapForPage would:
// a yanked quote never reaches the page at all.
func withoutSlot(page store.RecapPage, slot string, keep int) store.RecapPage {
	var out []store.RecapQuote
	kept := 0
	for _, q := range page.Quotes {
		if q.Slot == slot {
			if kept >= keep {
				continue
			}
			kept++
		}
		out = append(out, q)
	}
	page.Quotes = out
	return page
}

// TestYankedMessageOfTheNightPromotesFirstWallQuote. The page keeps its shape
// and nothing new is published: the promoted quote was already selected.
func TestYankedMessageOfTheNightPromotesFirstWallQuote(t *testing.T) {
	page := withoutSlot(fixturePage(t, defaultStats()), "message_of_the_night", 0)

	v := buildOrFail(t, page, nobodyOptedOut)
	if v.MessageOfTheNight == nil {
		t.Fatal("message of the night is empty; the first wall quote should have been promoted")
	}
	if got, want := v.MessageOfTheNight.MessageID, int64(102); got != want {
		t.Errorf("promoted message %d, want %d (the first wall quote)", got, want)
	}
	if v.Wall == nil {
		t.Fatal("wall disappeared; four quotes remained after the promotion")
	}
	if len(v.Wall.Quotes) != 4 {
		t.Fatalf("wall has %d quotes, want the 4 left after promotion", len(v.Wall.Quotes))
	}
	for _, q := range v.Wall.Quotes {
		if q.MessageID == 102 {
			t.Error("the promoted quote is still in the wall as well")
		}
	}

	doc := renderOrFail(t, v)
	if strings.Count(doc, `data-quote-id="102"`) != 1 {
		t.Error("the promoted quote renders more than once")
	}
}

// TestPromotionSkipsAQuoteTheTopSlotDoesNotAdmit.
//
// The generator admits affectionate trash talk on the wall and nowhere else. A
// yank of the message of the night must not smuggle it to the top: a removal
// request producing a worse page than the thing it removed is the opposite of
// what a yank is for.
func TestPromotionSkipsAQuoteTheTopSlotDoesNotAdmit(t *testing.T) {
	page := withoutSlot(fixturePage(t, defaultStats()), "message_of_the_night", 0)
	page = withVerdict(page, 102, "affectionate_trash_talk")

	v := buildOrFail(t, page, nobodyOptedOut)
	if v.MessageOfTheNight == nil {
		t.Fatal("nothing was promoted; four safe wall quotes were available")
	}
	if v.MessageOfTheNight.MessageID == 102 {
		t.Fatal("a wall-only quote was promoted to the top of the page")
	}
	if got, want := v.MessageOfTheNight.MessageID, int64(103); got != want {
		t.Errorf("promoted message %d, want %d (the first wall quote the top slot admits)", got, want)
	}
	// Refused for the top, not refused for the page.
	onWall := false
	for _, q := range v.Wall.Quotes {
		if q.MessageID == 102 {
			onWall = true
		}
	}
	if !onWall {
		t.Error("the skipped quote was dropped from the wall it was approved for")
	}
}

// TestPromotionFailsClosedOnAnUnknownVerdict. An empty or unrecognised verdict
// is not a permission, matching the generator's own default branch.
func TestPromotionFailsClosedOnAnUnknownVerdict(t *testing.T) {
	page := withoutSlot(fixturePage(t, defaultStats()), "message_of_the_night", 0)
	for _, q := range page.Quotes {
		page = withVerdict(page, q.MessageID, "")
	}

	v := buildOrFail(t, page, nobodyOptedOut)
	if v.MessageOfTheNight != nil {
		t.Fatalf("promoted %q with no verdict on it", v.MessageOfTheNight.Text)
	}
	doc := renderOrFail(t, v)
	if strings.Contains(doc, `<section class="motn">`) {
		t.Error("the hero block rendered with nothing in it")
	}
}

// TestYankedPeakQuoteRemovesTheWholeSection.
//
// recaps.stats is frozen at generation and a yank does not touch it, so the
// timestamp and the rate outlive the quote they belong to. Rendering the
// heading without the quote leaves a labelled gap pointing at the removal.
func TestYankedPeakQuoteRemovesTheWholeSection(t *testing.T) {
	page := withoutSlot(fixturePage(t, defaultStats()), "peak", 0)
	page = withoutSlot(page, "turn", 0)

	v := buildOrFail(t, page, nobodyOptedOut)
	if v.Peak != nil {
		t.Errorf("peak section survived its quote: %+v", v.Peak)
	}
	if v.Turn != nil {
		t.Errorf("turn section survived its quote: %+v", v.Turn)
	}
	doc := renderOrFail(t, v)
	for _, fragment := range []string{`<section class="peak">`, "Peak moment", `<section class="turn">`, "The turn"} {
		if strings.Contains(doc, fragment) {
			t.Errorf("the page still carries %q with no quote under it", fragment)
		}
	}
}

// TestThinWallIsOmittedRatherThanRenderedAlone. Never backfilled: publishing
// somebody new in answer to a removal request would be the worst possible
// answer to it.
func TestThinWallIsOmittedRatherThanRenderedAlone(t *testing.T) {
	page := withoutSlot(fixturePage(t, defaultStats()), "wall", 2)

	v := buildOrFail(t, page, nobodyOptedOut)
	if v.Wall != nil {
		t.Fatalf("a wall of 2 rendered; want no wall at all, got %+v", v.Wall)
	}
	if v.MessageOfTheNight == nil || v.MessageOfTheNight.MessageID != 101 {
		t.Error("dropping wall quotes disturbed the message of the night")
	}

	doc := renderOrFail(t, v)
	if strings.Contains(doc, "The wall") {
		t.Error("the wall heading rendered over an omitted wall")
	}
	for _, id := range []string{`data-quote-id="102"`, `data-quote-id="103"`} {
		if strings.Contains(doc, id) {
			t.Errorf("a quote from the omitted wall still rendered: %s", id)
		}
	}
}

func TestWallOfExactlyThreeStillRenders(t *testing.T) {
	page := withoutSlot(fixturePage(t, defaultStats()), "wall", 3)
	v := buildOrFail(t, page, nobodyOptedOut)
	if v.Wall == nil || len(v.Wall.Quotes) != 3 {
		t.Fatalf("wall = %+v, want three quotes", v.Wall)
	}
}

// TestApproximateTimingOmitsPeakAndTurn. A Bmiss scroll-and-dump gives order,
// not time; inferring these from capture time would present a guess as an
// observation.
func TestApproximateTimingOmitsPeakAndTurn(t *testing.T) {
	stats := defaultStats()
	stats.TimingQuality = "approximate"
	page := fixturePage(t, stats)

	v := buildOrFail(t, page, nobodyOptedOut)
	if v.Peak != nil {
		t.Errorf("peak moment rendered for an approximate-timing session: %+v", v.Peak)
	}
	if v.Turn != nil {
		t.Errorf("the turn rendered for an approximate-timing session: %+v", v.Turn)
	}
	if v.MessageOfTheNight == nil || v.Wall == nil {
		t.Fatal("approximate timing wrongly removed the quote sections")
	}
	if v.MessageOfTheNight.TimeLabel != "" {
		t.Errorf("a quote carried the time label %q under approximate timing",
			v.MessageOfTheNight.TimeLabel)
	}

	doc := renderOrFail(t, v)
	for _, heading := range []string{"Peak moment", "The turn"} {
		if strings.Contains(doc, heading) {
			t.Errorf("page rendered the %q heading under approximate timing", heading)
		}
	}
	// The peak and turn quotes are not smuggled into another section either.
	for _, id := range []string{`data-quote-id="107"`, `data-quote-id="108"`} {
		if strings.Contains(doc, id) {
			t.Errorf("a peak/turn quote leaked into another section: %s", id)
		}
	}
}

// TestUnknownTimingQualityIsTreatedAsApproximate: the fail-safe direction.
func TestUnknownTimingQualityIsTreatedAsApproximate(t *testing.T) {
	stats := defaultStats()
	stats.TimingQuality = ""
	v := buildOrFail(t, fixturePage(t, stats), nobodyOptedOut)
	if v.Peak != nil || v.Turn != nil {
		t.Error("an unstated timing quality rendered peak or turn")
	}
}

func TestExactTimingRendersPeakAndTurnInChannelTime(t *testing.T) {
	v := buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut)
	if v.Peak == nil || v.Turn == nil {
		t.Fatal("exact timing did not render peak and turn")
	}
	// 20:31 UTC in Asia/Kolkata is 02:01 the next day.
	if v.Peak.TimeLabel != "02:01" {
		t.Errorf("peak time label = %q, want 02:01 in the channel's timezone", v.Peak.TimeLabel)
	}
	if v.Peak.MessagesPerMinute != 92 {
		t.Errorf("peak rate = %d, want 92", v.Peak.MessagesPerMinute)
	}
	if v.Peak.Quote == nil || v.Peak.Quote.MessageID != 107 {
		t.Errorf("peak quote = %+v, want message 107", v.Peak.Quote)
	}
}

// TestOptOutIsRecheckedAtRender is the second of the two layers. The store
// already filters inside its own query; this proves the page refuses even when
// the store hands one through.
func TestOptOutIsRecheckedAtRender(t *testing.T) {
	page := fixturePage(t, defaultStats())

	v, dropped, err := BuildView(page, optedOut("kai_wr"))
	if err != nil {
		t.Fatalf("BuildView: %v", err)
	}
	if len(dropped) != 1 || dropped[0].MessageID != 101 || dropped[0].Reason != "author has opted out" {
		t.Fatalf("dropped = %+v, want exactly the opted-out message 101", dropped)
	}
	// The message of the night was theirs, so the first wall quote takes it.
	if v.MessageOfTheNight == nil || v.MessageOfTheNight.MessageID != 102 {
		t.Errorf("message of the night = %+v, want the promoted wall quote", v.MessageOfTheNight)
	}

	// The registry reaches the sections that merely name people, too: kai_wr is
	// the fixture's only streak, so the streaks section goes with them.
	if v.Streaks != nil {
		t.Errorf("streaks = %+v, want none once its only viewer opted out", v.Streaks)
	}

	doc := renderOrFail(t, v)
	if strings.Contains(doc, textMOTN) || strings.Contains(doc, "kai_wr") {
		t.Error("an opted-out author's words or handle reached the page")
	}
	if strings.Contains(doc, "Streaks") {
		t.Error("the streaks heading rendered over an emptied section")
	}
}

// TestNamedViewerWithoutAuthorKeyRefusesThePage: with no key there is no way to
// ask whether they opted out, and fail-closed is the only safe answer.
func TestNamedViewerWithoutAuthorKeyRefusesThePage(t *testing.T) {
	stats := defaultStats()
	stats.CameBack = []map[string]any{{"handle": "mira.hh", "away_days": 128}}
	if _, _, err := BuildView(fixturePage(t, stats), nobodyOptedOut); err == nil {
		t.Fatal("BuildView named a viewer it could not check the opt-out registry for")
	}
}

// TestOptOutCheckFailureRefusesThePage: if we cannot prove somebody has not
// opted out, we do not publish them, and a half page is not an option.
func TestOptOutCheckFailureRefusesThePage(t *testing.T) {
	failing := func(string) (bool, error) { return false, errors.New("database is down") }
	_, _, err := BuildView(fixturePage(t, defaultStats()), failing)
	if err == nil {
		t.Fatal("BuildView rendered a page it could not check opt-outs for")
	}
}

// TestTamperedQuoteHashIsDropped is the re-verification of text_sha256. The
// store's joins cannot catch a stored text that was altered after generation.
func TestTamperedQuoteHashIsDropped(t *testing.T) {
	page := fixturePage(t, defaultStats())
	for i := range page.Quotes {
		if page.Quotes[i].MessageID == 103 {
			page.Quotes[i].Text = "something nobody said"
		}
	}

	v, dropped, err := BuildView(page, nobodyOptedOut)
	if err != nil {
		t.Fatalf("BuildView: %v", err)
	}
	if len(dropped) != 1 || dropped[0].MessageID != 103 {
		t.Fatalf("dropped = %+v, want exactly message 103", dropped)
	}
	if dropped[0].Reason != "stored hash does not match stored text" {
		t.Errorf("drop reason = %q", dropped[0].Reason)
	}
	if doc := renderOrFail(t, v); strings.Contains(doc, "something nobody said") {
		t.Fatal("a quote whose hash did not match its text was rendered anyway")
	}
}

// TestQuoteWithoutProvenanceIsDropped. Attribution is sacred: no message id, no
// author, no timestamp, no render.
func TestQuoteWithoutProvenanceIsDropped(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*store.RecapQuote)
		reason string
	}{
		{"no message id", func(q *store.RecapQuote) { q.MessageID = 0 }, "quote has no source message id"},
		{"no handle", func(q *store.RecapQuote) { q.AuthorHandle = "" }, "quote has no author"},
		{"no author key", func(q *store.RecapQuote) { q.AuthorKey = "" }, "quote has no author"},
		{"no timestamp", func(q *store.RecapQuote) { q.SentAt = time.Time{} }, "quote has no timestamp"},
		{"already yanked", func(q *store.RecapQuote) { q.YankedAt = time.Now() }, "quote was yanked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page := fixturePage(t, defaultStats())
			for i := range page.Quotes {
				if page.Quotes[i].Slot == "wall" && page.Quotes[i].Rank == 1 {
					c.mutate(&page.Quotes[i])
				}
			}
			_, dropped, err := BuildView(page, nobodyOptedOut)
			if err != nil {
				t.Fatalf("BuildView: %v", err)
			}
			if len(dropped) != 1 || dropped[0].Reason != c.reason {
				t.Fatalf("dropped = %+v, want one drop for %q", dropped, c.reason)
			}
		})
	}
}

// TestUnapprovedRecapIsRefused. A recap is created pending and stays unreachable
// until a human approves it; the view refuses one as a second layer.
func TestUnapprovedRecapIsRefused(t *testing.T) {
	for _, state := range []string{"pending", "generating", "failed", "withdrawn"} {
		page := fixturePage(t, defaultStats())
		page.Recap.State = state
		if _, _, err := BuildView(page, nobodyOptedOut); err == nil {
			t.Errorf("BuildView built a page for a %q recap", state)
		}
	}
}

// TestUnreadableStatsRefuseThePage. A failed recap is a logged failure, not a
// half-rendered page.
func TestUnreadableStatsRefuseThePage(t *testing.T) {
	page := fixturePage(t, defaultStats())
	page.Recap.Stats = []byte(`{"unique_chatters": "sixty-eight"`)
	if _, _, err := BuildView(page, nobodyOptedOut); err == nil {
		t.Fatal("BuildView accepted unparseable stats")
	}
}

func TestUnknownChannelTimezoneRefusesThePage(t *testing.T) {
	page := fixturePage(t, defaultStats())
	page.Channel.Timezone = "Mars/Olympus_Mons"
	if _, _, err := BuildView(page, nobodyOptedOut); err == nil {
		t.Fatal("BuildView accepted an unknown timezone rather than failing loudly")
	}
}

func TestPeopleSectionsAreTemplatedFromIntegers(t *testing.T) {
	v := buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut)

	if v.CameBack == nil || len(v.CameBack.People) != 1 {
		t.Fatalf("came back = %+v", v.CameBack)
	}
	if got, want := v.CameBack.People[0].Detail, "back after 4 months"; got != want {
		t.Errorf("came-back detail = %q, want %q", got, want)
	}
	if v.NewVoices == nil || v.NewVoices.People[0].Detail != "first time in chat" {
		t.Errorf("new voices = %+v", v.NewVoices)
	}
	if v.Streaks == nil || v.Streaks.People[0].Detail != "here for 47 of your last 50 streams" {
		t.Errorf("streaks = %+v", v.Streaks)
	}
}

func TestAwayLabel(t *testing.T) {
	cases := map[int]string{
		0:   "",
		1:   "back after 1 day",
		9:   "back after 9 days",
		14:  "back after 2 weeks",
		59:  "back after 8 weeks",
		60:  "back after 2 months",
		128: "back after 4 months",
	}
	for days, want := range cases {
		if got := awayLabel(days); got != want {
			t.Errorf("awayLabel(%d) = %q, want %q", days, got, want)
		}
	}
}

func TestDurationLabel(t *testing.T) {
	cases := map[int]string{47: "47m", 60: "1h 00m", 202: "3h 22m"}
	for minutes, want := range cases {
		if got := durationLabel(minutes); got != want {
			t.Errorf("durationLabel(%d) = %q, want %q", minutes, got, want)
		}
	}
}

func TestReturningStatOmittedWithoutAPreviousStream(t *testing.T) {
	stats := defaultStats()
	stats.LastStreamChatters = 0
	stats.ReturningChatters = 0
	v := buildOrFail(t, fixturePage(t, stats), nobodyOptedOut)
	for _, item := range v.Stats.Items {
		if item.Label == "back from last stream" {
			t.Error("a returning stat rendered with no previous stream to compare against")
		}
	}
}
