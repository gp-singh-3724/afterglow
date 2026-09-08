// Package ingest defines the normalised chat message shape and the ChatSource
// interface every platform reader implements. Nothing in this package touches a
// database, a clock, or a network, so all of it is testable against fixtures.
//
// See capture/host/CONTRACT.md for the Bmiss wire format these types are
// normalised from.
package ingest

import (
	"encoding/json"
	"strings"
	"time"
)

// Platform identifies where a message came from.
type Platform string

const (
	PlatformBmiss   Platform = "bmiss"
	PlatformTwitch  Platform = "twitch"
	PlatformYouTube Platform = "youtube"
)

// Kind separates real viewer speech from the join, gift and system lines that
// mobile chat views interleave with it. Only KindChat is ever quotable; the rest
// are relationship-scoring input only.
type Kind string

const (
	KindChat   Kind = "chat"
	KindGift   Kind = "gift"
	KindJoin   Kind = "join"
	KindLike   Kind = "like"
	KindSystem Kind = "system"
)

// TextSource records where the bytes physically came from. An accessibility
// content description is authored by the app, not by the viewer, so it can never
// be quoted. This is "never generate a viewer's words" enforced at the point the
// bytes enter the system rather than at the point they are rendered.
type TextSource string

const (
	TextFromNode               TextSource = "node_text"
	TextFromContentDescription TextSource = "content_description"
	TextFromAPI                TextSource = "api"
)

// HandleConfidence records how certain we are that AuthorHandle is really the
// author. Bmiss sometimes renders "handle: message" as a single span-styled
// view, which accessibility flattens into one string; splitting it is a guess.
type HandleConfidence string

const (
	HandleExact   HandleConfidence = "exact"
	HandleSplit   HandleConfidence = "split"
	HandleUnknown HandleConfidence = "unknown"
)

// Inline is a non-text element that appeared inside a message: an emote, a
// sticker, a badge image. It is kept beside the text rather than substituted
// into it, so that Text stays exactly what the viewer typed.
type Inline struct {
	Kind string `json:"kind"` // "emote" | "image"
	Desc string `json:"desc"`
	At   int    `json:"at"` // codepoint offset into Text
}

// Message is one chat line, normalised across sources.
//
// Text is passed through byte-for-byte from capture to render. Nothing in this
// codebase modifies it.
type Message struct {
	Platform   Platform
	ChannelKey string // platform-native channel identity (bmiss: the room handle)

	// SourceID is the platform's own message id, empty when the platform has
	// none. Bmiss has none, which is why DedupeKey exists.
	SourceID string

	AuthorHandle     string // byte-exact, exactly as displayed. For display only.
	AuthorKey        string // normalised. The join key for identity, opt-outs and stats.
	AuthorSourceID   string // platform user id; empty on Bmiss
	HandleConfidence HandleConfidence

	Text       string
	Inline     []Inline
	Badges     []string
	Kind       Kind
	TextSource TextSource
	Truncated  bool

	// SentAt is when the viewer sent the message. SentAtExact is false when it
	// was derived from observation rather than read from the platform, in which
	// case relative ordering is trustworthy but wall-clock is not.
	SentAt      time.Time
	SentAtExact bool

	CapturedAt     time.Time // when we observed it; always exact
	CaptureOrdinal int       // which capture run within the session produced it
	Seq            int       // display order within that capture run, 1-based

	// Extra carries source-specific fields (Twitch badges and emote ranges,
	// YouTube like counts) opaquely, so they survive normalisation without
	// widening the core type. Only a source-specific scoring adapter may read it.
	Extra json.RawMessage
}

// Quotable reports whether this message may ever appear on a recap page as
// something a viewer said. Every quote path must pass through this gate.
//
// A message is quotable only when a real viewer really typed it: it must be
// chat rather than a join or gift line, its bytes must have come from a text
// node rather than an app-authored content description, its author must be
// known, it must not be a visually truncated fragment, and it must contain
// something other than whitespace.
func (m Message) Quotable() bool {
	return m.Kind == KindChat &&
		m.TextSource != TextFromContentDescription &&
		m.HandleConfidence != HandleUnknown &&
		!m.Truncated &&
		strings.TrimSpace(m.Text) != ""
}

// CountsForRelationship reports whether this message may contribute to an
// author's relationship signals. This is deliberately laxer than Quotable: a
// gift or a join line is real evidence that someone showed up, and on Bmiss it
// is the only evidence we get for viewers who never speak. An unattributable
// row is still excluded, because we cannot credit it to anyone.
func (m Message) CountsForRelationship() bool {
	return m.HandleConfidence != HandleUnknown && m.AuthorKey != ""
}
