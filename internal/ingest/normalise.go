package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
)

// unitSep separates fields inside a hashed key. It is a control character, so it
// cannot occur in a handle or in message text and cannot be used to forge a
// collision by embedding a separator in a field.
const unitSep = "\x1f"

// AuthorKey normalises a displayed handle to a stable identity.
//
// Display always uses the raw handle; joins, opt-outs and relationship stats
// always use the key. The two must never be swapped: showing a normalised handle
// on the page would misspell someone's name, and joining on a raw handle would
// split one regular into several strangers.
//
// It folds fullwidth Latin to ASCII, strips zero-width and other format
// characters, collapses internal whitespace, trims, and lowercases.
//
// It deliberately does NOT fold homoglyphs across scripts: Cyrillic "а" and
// Latin "a" stay different people. Merging them would let a crafted lookalike
// handle inherit a real regular's standing, which is worse than the impersonation
// it would prevent. See testdata/bmiss for the fixture that pins this.
func AuthorKey(handle string) string {
	var b strings.Builder
	b.Grow(len(handle))
	lastWasSpace := false
	for _, r := range handle {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			// Fullwidth Latin block maps onto ASCII by a fixed offset. Common
			// from CJK input methods, which this platform's audience uses.
			b.WriteRune(r - 0xFEE0)
			lastWasSpace = false
		case r == 0x3000:
			// Ideographic space.
			if !lastWasSpace {
				b.WriteRune(' ')
				lastWasSpace = true
			}
		case unicode.Is(unicode.Cf, r) || r == 0xFEFF:
			// Zero-width joiners, bidi marks, BOM. Invisible, so they must not
			// make two identical-looking handles into two people.
		case unicode.IsSpace(r):
			if !lastWasSpace {
				b.WriteRune(' ')
				lastWasSpace = true
			}
		default:
			b.WriteRune(r)
			lastWasSpace = false
		}
	}
	return strings.ToLower(strings.TrimSpace(b.String()))
}

// MessageDigest is the shared derivation behind both the wire message key and
// the store's dedupe key. See capture/host/CONTRACT.md.
//
// The inputs are exactly what the capture side can see without implementing any
// normalisation of its own, which is what lets a Python producer, a Kotlin
// producer and this Go reader all compute the same value.
//
// Position and capture time are deliberately excluded. Including either would
// make the same message hash differently in every scroll pass, which defeats the
// entire purpose: the key exists so that re-scrolling the same chat produces
// identical keys and re-ingest is a no-op.
func MessageDigest(sessionKey, handle, text string, kind Kind) [32]byte {
	// The digest is defined over the WIRE row_kind, not the internal Kind name.
	// A producer only ever knows the wire vocabulary, so hashing the internal
	// name would make every chat message hash differently on the two sides —
	// "chat" here versus "message" on the wire.
	return sha256.Sum256([]byte(
		sessionKey + unitSep + handle + unitSep + text + unitSep + RowKind(kind),
	))
}

// RowKind maps an internal Kind to the wire row_kind vocabulary in
// capture/host/CONTRACT.md. It is the inverse of the reader's row_kind parsing
// and is part of the key derivation, so the two vocabularies must stay in step.
func RowKind(k Kind) string {
	switch k {
	case KindChat:
		return "message"
	case KindJoin:
		return "join"
	case KindGift:
		return "gift"
	case KindLike:
		return "like"
	default:
		return "system"
	}
}

// MessageKeyHex is the msg_key as it appears on the wire: the first 8 bytes of
// the digest, hex encoded to 16 lowercase characters.
func MessageKeyHex(sessionKey, handle, text string, kind Kind) string {
	d := MessageDigest(sessionKey, handle, text, kind)
	return hex.EncodeToString(d[:8])
}

// DedupeKey is the 16-byte key stored in messages.dedupe_key and enforced by
// UNIQUE (session_id, dedupe_key).
//
// When the platform supplies its own message id that id is authoritative, since
// it is a better identity than anything we could derive. When it does not
// (Bmiss), the key is the content digest above.
//
// The wire msg_key is the hex of this key's first 8 bytes, so the reader can
// verify a producer's key rather than trusting it.
func DedupeKey(m Message, sessionKey string) [16]byte {
	var out [16]byte
	if m.SourceID != "" {
		d := sha256.Sum256([]byte(
			"id" + unitSep + string(m.Platform) + unitSep + m.SourceID,
		))
		copy(out[:], d[:16])
		return out
	}
	d := MessageDigest(sessionKey, m.AuthorHandle, m.Text, m.Kind)
	copy(out[:], d[:16])
	return out
}

// VerifyMessageKey reports whether a producer-supplied msg_key matches the key
// this reader derives from the same fields.
//
// A mismatch means the producer and the reader disagree about the derivation —
// an encoding bug, a stale capture build, or a key_version bump that was not
// carried across. It is a reject reason, never something to repair.
func VerifyMessageKey(claimed, sessionKey, handle, text string, kind Kind) bool {
	return claimed == MessageKeyHex(sessionKey, handle, text, kind)
}
