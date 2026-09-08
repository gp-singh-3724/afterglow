package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/store"
)

// minWallQuotes is the floor below which the wall is not rendered at all.
//
// A yank can empty slots at render time. One lonely quote under a heading that
// promises a wall reads as a mistake, so below this the section is dropped. It
// is never backfilled from unselected candidates: publishing somebody new in
// response to a removal request would be the worst possible answer to it.
const minWallQuotes = 3

// RecapView is the whole page, ready to render.
//
// Every section is a pointer and the template guards each one with {{with}}.
// That single decision is what makes both kinds of degradation work with no
// special cases anywhere: a channel with too little history simply has nil
// sections, and a section emptied by a yank at render time arrives here as nil
// too. A section with nothing in it is omitted silently, heading and all.
type RecapView struct {
	Channel   string
	DateLabel string

	Title         string
	OGTitle       string
	OGDescription string

	// Indexable is false for an unlisted recap, which is the default. The people
	// quoted agreed to chat, not to a search result.
	Indexable bool

	MessageOfTheNight *QuoteView
	Wall              *WallView
	Peak              *MomentView
	Turn              *MomentView
	CameBack          *PeopleView
	NewVoices         *PeopleView
	Streaks           *PeopleView
	Stats             *StatsView
}

// QuoteView is one viewer's message on the page.
//
// Text is byte-for-byte what they typed; nothing in this package alters it.
// MessageID is rendered as data-quote-id, which exists so a test can parse the
// page and prove every rendered quote against its source message.
type QuoteView struct {
	MessageID int64
	Author    string
	Standing  string
	Text      string
	SentAt    time.Time

	// TimeLabel is empty when the session's timing is approximate. A Bmiss
	// capture knows the order messages arrived in, not the clock time they were
	// sent at, and printing a capture time beside a quote would present a guess
	// as an observation.
	TimeLabel string
}

// WallView is the 5-8 messages under the message of the night.
type WallView struct {
	Quotes []QuoteView
}

// MomentView is a peak or a turn. It renders only for a session whose timing is
// exact; see buildMoment.
type MomentView struct {
	TimeLabel         string
	MessagesPerMinute int
	Quote             *QuoteView
}

// PersonView is one named viewer with a detail sentence. Detail is templated
// from integers by this package. The model never writes it.
type PersonView struct {
	Handle string
	Detail string
}

// PeopleView backs "who came back", "new voices" and "streaks".
type PeopleView struct {
	People []PersonView
}

// StatView is one number and what it counts.
type StatView struct {
	Value string
	Label string
}

// StatsView carries only the stats that mean something. There is deliberately
// no field for raw view count: that number is already everywhere and makes
// people feel worse, so it is absent from the type rather than merely unused.
type StatsView struct {
	Items []StatView
}

// DroppedQuote records a quote that BuildView refused to render and why.
//
// Dropping is the safe direction, but it is never silent: the handler logs
// every one at ERROR and the tests fail on any. A drop here means the store's
// own guard let something through, which is a bug worth being loud about.
type DroppedQuote struct {
	QuoteID   int64
	MessageID int64
	Reason    string
}

// OptOutFunc reports whether an author key has opted out of being quoted.
//
// The opt-out is enforced twice, deliberately. store.RecapForPage applies it
// inside the only query that loads quotes, so it cannot be forgotten; this is
// the second, independent layer, on a different code path, because forgetting
// one of the two is the likely failure. An error here is fatal to the page: if
// we cannot prove somebody has not opted out, we do not publish them.
type OptOutFunc func(authorKey string) (bool, error)

// recapStats is the JSON shape of recaps.stats. The recap generator writes it;
// this package only reads it.
//
// TimingQuality is copied here from sessions.timing_quality at generation time
// rather than read live, so that a recap is a frozen artifact: re-marking a
// session later must not silently change a page somebody already shared. An
// absent or unrecognised value counts as approximate, which is the fail-safe
// direction -- it omits the two sections that would otherwise be inferred.
type recapStats struct {
	TimingQuality string `json:"timing_quality"`

	UniqueChatters     int `json:"unique_chatters"`
	DurationMinutes    int `json:"duration_minutes"`
	ReturningChatters  int `json:"returning_chatters"`
	LastStreamChatters int `json:"last_stream_chatters"`

	CameBack  []returnedViewer `json:"came_back"`
	NewVoices []newVoice       `json:"new_voices"`
	Streaks   []streak         `json:"streaks"`

	Peak *moment `json:"peak"`
	Turn *moment `json:"turn"`
}

// AuthorKey is required on every named viewer, not just on quotes. Being named
// in "who came back" is being published just as much as being quoted is, so the
// opt-out registry has to reach these sections, and Handle is a display string
// that cannot be matched against it.
type returnedViewer struct {
	Handle    string `json:"handle"`
	AuthorKey string `json:"author_key"`
	AwayDays  int    `json:"away_days"`
}

type newVoice struct {
	Handle    string `json:"handle"`
	AuthorKey string `json:"author_key"`
}

type streak struct {
	Handle    string `json:"handle"`
	AuthorKey string `json:"author_key"`
	Attended  int    `json:"attended"`
	Of        int    `json:"of"`
}

type moment struct {
	At                time.Time `json:"at"`
	MessagesPerMinute int       `json:"messages_per_minute"`
}

// BuildView turns a loaded page into the view model the template renders.
//
// It returns three things: the view, the quotes it refused, and an error. The
// error means the page must not be rendered at all -- a failed recap is a
// logged failure, not a half-rendered page. The refusals mean the page renders
// with less on it, which is what a yank is supposed to do.
func BuildView(page store.RecapPage, isOptedOut OptOutFunc) (RecapView, []DroppedQuote, error) {
	if page.Recap.State != "ready" {
		return RecapView{}, nil, fmt.Errorf("web: recap %d is in state %q, not ready",
			page.Recap.ID, page.Recap.State)
	}

	var stats recapStats
	if len(page.Recap.Stats) > 0 {
		if err := json.Unmarshal(page.Recap.Stats, &stats); err != nil {
			return RecapView{}, nil, fmt.Errorf("web: reading stats of recap %d: %w",
				page.Recap.ID, err)
		}
	}

	loc, err := channelLocation(page.Channel)
	if err != nil {
		return RecapView{}, nil, err
	}
	timingExact := stats.TimingQuality == "exact"

	// Slotted as stored rows rather than as view models, because degradeQuotes
	// has to read the hostile-read verdict and QuoteView deliberately does not
	// carry it: the model's judgement is operator-facing and must not be
	// reachable from anything the template can render.
	bySlot := map[string][]store.RecapQuote{}
	var dropped []DroppedQuote
	for _, q := range page.Quotes {
		reason, err := renderableQuote(q, isOptedOut)
		if err != nil {
			return RecapView{}, nil, err
		}
		if reason != "" {
			dropped = append(dropped, DroppedQuote{QuoteID: q.ID, MessageID: q.MessageID, Reason: reason})
			continue
		}
		bySlot[q.Slot] = append(bySlot[q.Slot], q)
	}

	topQuote, wallQuotes := degradeQuotes(bySlot["message_of_the_night"], bySlot["wall"])
	motn := quoteViewPtr(topQuote, loc, timingExact)
	wall := quoteViews(wallQuotes, loc, timingExact)
	peakQuote := quoteViewPtr(firstQuote(bySlot["peak"]), loc, timingExact)
	turnQuote := quoteViewPtr(firstQuote(bySlot["turn"]), loc, timingExact)

	dateLabel := page.Recap.LocalDate.Format("2 January 2006")
	channel := page.Channel.DisplayName
	if channel == "" {
		channel = page.Channel.Slug
	}

	v := RecapView{
		Channel:   channel,
		DateLabel: dateLabel,
		// Static templated strings. OG images are out of scope, so there is no
		// og:image and the unfurl is the title and description alone.
		Title:         channel + " on " + dateLabel + " — Afterglow",
		OGTitle:       channel + " on " + dateLabel + " — Afterglow",
		OGDescription: "What chat said to " + channel + " on " + dateLabel + ". Real messages, quoted exactly, nothing generated.",
		Indexable:     page.Recap.Visibility == "public",

		MessageOfTheNight: motn,
		Peak:              buildMoment(stats.Peak, peakQuote, loc, timingExact),
		Turn:              buildMoment(stats.Turn, turnQuote, loc, timingExact),
		Stats:             buildStats(stats),
	}
	if len(wall) > 0 {
		v.Wall = &WallView{Quotes: wall}
	}

	for _, section := range []struct {
		into    **PeopleView
		entries []personEntry
	}{
		{&v.CameBack, cameBackEntries(stats.CameBack)},
		{&v.NewVoices, newVoiceEntries(stats.NewVoices)},
		{&v.Streaks, streakEntries(stats.Streaks)},
	} {
		people, err := namedPeople(section.entries, isOptedOut)
		if err != nil {
			return RecapView{}, nil, err
		}
		if len(people) > 0 {
			*section.into = &PeopleView{People: people}
		}
	}
	return v, dropped, nil
}

// renderableQuote is the second, defensive layer over what the store already
// filtered. It returns the reason a quote must not render, or "".
//
// It re-verifies the frozen text_sha256 as well as the yank and the opt-out.
// The hash check is what catches the case the joins cannot: a quote whose
// stored text was altered after the recap was saved.
func renderableQuote(q store.RecapQuote, isOptedOut OptOutFunc) (string, error) {
	if !q.YankedAt.IsZero() {
		return "quote was yanked", nil
	}
	sum := sha256.Sum256([]byte(q.Text))
	if !bytes.Equal(sum[:], q.TextSHA256) {
		return "stored hash does not match stored text", nil
	}
	// Attribution is sacred: a quote with no message id, no author or no words
	// cannot be traced back to anybody, so it does not render.
	if q.MessageID == 0 {
		return "quote has no source message id", nil
	}
	if q.AuthorHandle == "" || q.AuthorKey == "" {
		return "quote has no author", nil
	}
	if q.SentAt.IsZero() {
		return "quote has no timestamp", nil
	}
	if strings.TrimSpace(q.Text) == "" {
		return "quote has no text", nil
	}
	if isOptedOut == nil {
		return "", fmt.Errorf("web: no opt-out check supplied for quote %d", q.ID)
	}
	out, err := isOptedOut(q.AuthorKey)
	if err != nil {
		return "", fmt.Errorf("web: checking opt-out for quote %d: %w", q.ID, err)
	}
	if out {
		return "author has opted out", nil
	}
	return "", nil
}

func quoteView(q store.RecapQuote, loc *time.Location, timingExact bool) QuoteView {
	v := QuoteView{
		MessageID: q.MessageID,
		Author:    q.AuthorHandle,
		Standing:  q.Standing,
		Text:      q.Text,
		SentAt:    q.SentAt,
	}
	if timingExact {
		v.TimeLabel = q.SentAt.In(loc).Format("15:04")
	}
	return v
}

// degradeQuotes applies the two render-time rules a yank triggers.
//
// If the message of the night is gone, the first wall quote the top slot admits
// is promoted into its place -- the page keeps its shape and nothing new is
// published, because that quote had already been selected and approved. If what
// is left of the wall is below the floor, the wall goes rather than standing
// there half empty.
//
// Promotion is not automatic. A quote was approved FOR THE SLOT IT IS IN, and
// the hostile read is slot-sensitive: a fond insult from a long-standing
// regular belongs on the wall among other quotes and nowhere near the top of
// the page. See admissibleAtTop.
func degradeQuotes(motn, wall []store.RecapQuote) (*store.RecapQuote, []store.RecapQuote) {
	var top *store.RecapQuote
	if len(motn) > 0 {
		q := motn[0]
		top = &q
	} else {
		for i, q := range wall {
			if !admissibleAtTop(q) {
				continue
			}
			promoted := q
			top = &promoted
			wall = append(wall[:i:i], wall[i+1:]...)
			break
		}
	}
	if len(wall) < minWallQuotes {
		return top, nil
	}
	return top, wall
}

// admissibleAtTop reports whether an already-approved quote may be moved into
// the message-of-the-night slot by a render-time promotion.
//
// The generator's rule (recap.Admit) admits affectionate trash talk on the wall
// and NOWHERE else. Render time has to honour the same restriction or a yank
// would produce a worse page than the quote it removed, which is the opposite
// of what a removal request should do. Only "safe" is promoted: an empty or
// unrecognised verdict is not a permission, matching the generator's own
// fail-closed default.
//
// The verdict string is compared literally rather than through internal/recap,
// because the recap package's tests import this one and the dependency cannot
// run both ways. recap_quotes.hostile_verdict is the contract between them.
func admissibleAtTop(q store.RecapQuote) bool {
	return q.HostileVerdict == "safe"
}

func firstQuote(qs []store.RecapQuote) *store.RecapQuote {
	if len(qs) == 0 {
		return nil
	}
	q := qs[0]
	return &q
}

func quoteViews(qs []store.RecapQuote, loc *time.Location, timingExact bool) []QuoteView {
	if len(qs) == 0 {
		return nil
	}
	out := make([]QuoteView, 0, len(qs))
	for _, q := range qs {
		out = append(out, quoteView(q, loc, timingExact))
	}
	return out
}

func quoteViewPtr(q *store.RecapQuote, loc *time.Location, timingExact bool) *QuoteView {
	if q == nil {
		return nil
	}
	v := quoteView(*q, loc, timingExact)
	return &v
}

// buildMoment returns nil unless the session's timing is exact AND the quote
// that anchors the moment survived.
//
// Peak and turn are claims about when things happened. A Bmiss scroll-and-dump
// capture gives order, not time, so inferring either from capture time would
// present a guess as an observation. Omitting them is the honest answer.
//
// The quote is required because recaps.stats is frozen at generation and a yank
// does not touch it: the rate and the timestamp outlive the line they belong
// to. Rendering the heading without it leaves a labelled hole pointing straight
// at the removal it was meant to hide, and there is no empty state anywhere on
// this page.
func buildMoment(m *moment, quote *QuoteView, loc *time.Location, timingExact bool) *MomentView {
	if !timingExact || m == nil || m.At.IsZero() || quote == nil {
		return nil
	}
	return &MomentView{
		TimeLabel:         m.At.In(loc).Format("15:04"),
		MessagesPerMinute: m.MessagesPerMinute,
		Quote:             quote,
	}
}

// personEntry is one named viewer on the way to a PeopleView.
type personEntry struct {
	Handle    string
	AuthorKey string
	Detail    string
}

// namedPeople drops entries with nothing to say and refuses the whole page for
// an entry with no author key.
//
// A missing key is a generator bug, and the fail-closed answer is the only safe
// one: without it there is no way to ask whether this person opted out, and
// naming somebody who asked not to be named is exactly what the registry exists
// to prevent. Failing loudly beats quietly dropping a real regular.
func namedPeople(entries []personEntry, isOptedOut OptOutFunc) ([]PersonView, error) {
	var people []PersonView
	for _, e := range entries {
		if e.Handle == "" || e.Detail == "" {
			continue
		}
		if e.AuthorKey == "" {
			return nil, fmt.Errorf("web: named viewer %q has no author key, so opt-out cannot be checked", e.Handle)
		}
		out, err := isOptedOut(e.AuthorKey)
		if err != nil {
			return nil, fmt.Errorf("web: checking opt-out for %q: %w", e.Handle, err)
		}
		if out {
			continue
		}
		people = append(people, PersonView{Handle: e.Handle, Detail: e.Detail})
	}
	return people, nil
}

func cameBackEntries(viewers []returnedViewer) []personEntry {
	entries := make([]personEntry, 0, len(viewers))
	for _, v := range viewers {
		entries = append(entries, personEntry{
			Handle: v.Handle, AuthorKey: v.AuthorKey, Detail: awayLabel(v.AwayDays),
		})
	}
	return entries
}

func newVoiceEntries(voices []newVoice) []personEntry {
	entries := make([]personEntry, 0, len(voices))
	for _, v := range voices {
		entries = append(entries, personEntry{
			Handle: v.Handle, AuthorKey: v.AuthorKey, Detail: "first time in chat",
		})
	}
	return entries
}

func streakEntries(streaks []streak) []personEntry {
	entries := make([]personEntry, 0, len(streaks))
	for _, s := range streaks {
		detail := ""
		if s.Of > 0 && s.Attended > 0 {
			detail = fmt.Sprintf("here for %d of your last %d streams", s.Attended, s.Of)
		}
		entries = append(entries, personEntry{
			Handle: s.Handle, AuthorKey: s.AuthorKey, Detail: detail,
		})
	}
	return entries
}

// buildStats assembles the three stats that mean something. Each is omitted
// individually when it is not known, and the section disappears when none are.
func buildStats(s recapStats) *StatsView {
	var items []StatView
	if s.UniqueChatters > 0 {
		items = append(items, StatView{
			Value: strconv.Itoa(s.UniqueChatters),
			Label: "people in chat",
		})
	}
	if s.DurationMinutes > 0 {
		items = append(items, StatView{Value: durationLabel(s.DurationMinutes), Label: "on air"})
	}
	// Returning is only meaningful against a previous stream we actually
	// captured. With no previous stream there is no comparison to make, and
	// inventing a denominator would be a lie in a stat box.
	if s.LastStreamChatters > 0 {
		items = append(items, StatView{
			Value: fmt.Sprintf("%d of %d", s.ReturningChatters, s.LastStreamChatters),
			Label: "back from last stream",
		})
	}
	if len(items) == 0 {
		return nil
	}
	return &StatsView{Items: items}
}

// awayLabel turns a gap in days into a phrase. Coarse on purpose: "back after 4
// months" is what a person would say, and the exact day count is not the point.
func awayLabel(days int) string {
	switch {
	case days <= 0:
		return ""
	case days < 14:
		return fmt.Sprintf("back after %s", plural(days, "day"))
	case days < 60:
		return fmt.Sprintf("back after %s", plural(days/7, "week"))
	default:
		return fmt.Sprintf("back after %s", plural(days/30, "month"))
	}
}

func durationLabel(minutes int) string {
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dh %02dm", minutes/60, minutes%60)
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// channelLocation resolves the channel's timezone. An unknown zone is an error
// rather than a silent fall back to UTC, because every time on the page would
// then be wrong without saying so.
func channelLocation(c store.Channel) (*time.Location, error) {
	if c.Timezone == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("web: channel %q has unknown timezone %q: %w", c.Slug, c.Timezone, err)
	}
	return loc, nil
}
