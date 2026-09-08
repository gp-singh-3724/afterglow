package bmiss

import (
	"github.com/gurpreetsingh/afterglow/internal/ingest"
)

// KindFromRow maps a wire row_kind to an internal Kind.
//
// Unknown values fail closed to KindSystem. A row_kind this build has never
// heard of is not speech until proven otherwise: treating it as chat would let
// a future record type become a quotable message on the recap page without
// anyone deciding that it should.
func KindFromRow(rowKind string) ingest.Kind {
	switch rowKind {
	case "message":
		return ingest.KindChat
	case "join":
		return ingest.KindJoin
	case "gift":
		return ingest.KindGift
	case "like":
		return ingest.KindLike
	default:
		return ingest.KindSystem
	}
}

// confidenceFromWire maps the wire handle_confidence to the internal value,
// failing closed to HandleUnknown so that an unrecognised value can never make
// a message quotable or creditable.
func confidenceFromWire(s string) ingest.HandleConfidence {
	switch s {
	case string(ingest.HandleExact):
		return ingest.HandleExact
	case string(ingest.HandleSplit):
		return ingest.HandleSplit
	default:
		return ingest.HandleUnknown
	}
}

// textSourceFromWire maps the wire text_source, failing closed to
// TextFromContentDescription — the non-quotable value. An unrecognised source
// is one we cannot vouch for, and vouching wrongly would put app-authored words
// in a viewer's mouth.
func textSourceFromWire(s string) ingest.TextSource {
	switch s {
	case string(ingest.TextFromNode):
		return ingest.TextFromNode
	case string(ingest.TextFromAPI):
		return ingest.TextFromAPI
	default:
		return ingest.TextFromContentDescription
	}
}

// toMessage normalises one wire row.
//
// Text is copied across untouched. The only derived field is AuthorKey, and the
// raw handle is preserved alongside it because the page must spell people's
// names the way they spell them.
func toMessage(row Row, hdr RunStart, seq int) ingest.Message {
	inline := make([]ingest.Inline, 0, len(row.Inline))
	for _, in := range row.Inline {
		inline = append(inline, ingest.Inline{Kind: in.Kind, Desc: in.Desc, At: in.At})
	}

	m := ingest.Message{
		Platform:         ingest.PlatformBmiss,
		ChannelKey:       hdr.TargetHandle,
		AuthorHandle:     row.Handle,
		AuthorKey:        ingest.AuthorKey(row.Handle),
		HandleConfidence: confidenceFromWire(row.HandleConfidence),
		Text:             row.Text,
		Inline:           inline,
		Badges:           row.Badges,
		Kind:             KindFromRow(row.RowKind),
		TextSource:       textSourceFromWire(row.TextSource),
		Truncated:        row.Truncated,
		CapturedAt:       row.CapturedAt,
		CaptureOrdinal:   1, // the store assigns the real ordinal when it resolves the session
		Seq:              seq,
	}

	// Bmiss shows no per-message send time in the common case, so capture time
	// stands in for it and is marked inexact. Relative ordering is trustworthy;
	// wall-clock is not, and the recap page must not print an inexact time as
	// if it were when the message was sent.
	//
	// If reconnaissance finds a displayed timestamp, app_ts arrives populated
	// and this is where it gets resolved into an exact SentAt.
	m.SentAt = row.CapturedAt
	m.SentAtExact = false

	return m
}
