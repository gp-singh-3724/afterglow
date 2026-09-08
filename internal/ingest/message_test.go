package ingest

import (
	"testing"
	"time"
)

// quotableMessage is a message that passes every gate, so each test below can
// break exactly one thing and assert that one thing is what excluded it.
func quotableMessage() Message {
	return Message{
		Platform:         PlatformBmiss,
		ChannelKey:       "anaya",
		AuthorHandle:     "kai_wr",
		AuthorKey:        "kai_wr",
		HandleConfidence: HandleExact,
		Text:             "you sounded so much happier tonight",
		Kind:             KindChat,
		TextSource:       TextFromNode,
		SentAt:           time.Date(2026, 9, 8, 19, 33, 20, 0, time.UTC),
		CapturedAt:       time.Date(2026, 9, 8, 19, 33, 20, 0, time.UTC),
	}
}

func TestQuotable(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Message)
		want    bool
		because string
	}{
		{"a real chat message", func(*Message) {}, true,
			"the baseline must pass or every other case below is meaningless"},

		{"a join line", func(m *Message) { m.Kind = KindJoin }, false,
			"nobody said it; it is attendance evidence, not speech"},
		{"a gift line", func(m *Message) { m.Kind = KindGift }, false,
			"the app wrote it, not the viewer"},
		{"a system line", func(m *Message) { m.Kind = KindSystem }, false,
			"the app wrote it, not the viewer"},

		{"text from a content description", func(m *Message) { m.TextSource = TextFromContentDescription }, false,
			"a content description is authored by the app; quoting it would put words in a viewer's mouth"},

		{"an unattributable handle", func(m *Message) { m.HandleConfidence = HandleUnknown }, false,
			"attribution is sacred; without a known author it cannot render"},

		{"a visually truncated message", func(m *Message) { m.Truncated = true }, false,
			"a half sentence quoted in 44px type misrepresents what was said"},

		{"empty text", func(m *Message) { m.Text = "" }, false,
			"nothing to quote"},
		{"whitespace only", func(m *Message) { m.Text = "   \n\t " }, false,
			"nothing to quote"},

		{"a short but real message", func(m *Message) { m.Text = "ily" }, true,
			"short warmth is exactly the drizzle this product exists to rescue"},
		{"an emoji plus real words", func(m *Message) { m.Text = "that was perfect ❤️" }, true,
			"an emote alongside words is still something a viewer typed"},

		{"a split handle", func(m *Message) { m.HandleConfidence = HandleSplit }, true,
			"a colon split is a guess about where the handle ends, not about who said it"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := quotableMessage()
			tt.mutate(&m)
			if got := m.Quotable(); got != tt.want {
				t.Errorf("Quotable() = %v, want %v — %s", got, tt.want, tt.because)
			}
		})
	}
}

func TestCountsForRelationshipIsLaxerThanQuotable(t *testing.T) {
	// A join line is the only evidence Bmiss gives us that a viewer who never
	// speaks turned up at all. It must never be quoted, and it must still count.
	join := quotableMessage()
	join.Kind = KindJoin
	join.Text = ""

	if join.Quotable() {
		t.Error("a join line must never be quotable")
	}
	if !join.CountsForRelationship() {
		t.Error("a join line is attendance evidence and must count toward relationship signals")
	}
}

func TestUnattributableCountsForNothing(t *testing.T) {
	// If we cannot say who spoke, we can neither quote them nor credit them.
	m := quotableMessage()
	m.HandleConfidence = HandleUnknown

	if m.Quotable() {
		t.Error("an unattributable message must not be quotable")
	}
	if m.CountsForRelationship() {
		t.Error("an unattributable message must not be credited to anyone")
	}
}
