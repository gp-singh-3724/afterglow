package ingest

import (
	"encoding/hex"
	"testing"
)

func TestAuthorKeyFolds(t *testing.T) {
	tests := []struct {
		name       string
		a, b       string
		wantSameAs bool
	}{
		{"case", "kai", "KAI", true},
		{"trailing space", "kai", "kai ", true},
		{"internal double space", "the kai", "the  kai", true},
		{"zero width space", "kai", "kai\u200b", true},
		{"zero width joiner", "kai", "ka\u200di", true},
		{"bom", "kai", "\ufeffkai", true},
		{"rtl mark", "kai", "kai\u200f", true},
		{"fullwidth latin", "kai", "\uff4b\uff41\uff49", true},
		{"ideographic space", "the kai", "the\u3000kai", true},

		// Deliberately NOT folded. Cyrillic "а" is a different person; folding
		// it would let a lookalike handle inherit a real regular's standing.
		{"cyrillic homoglyph", "kai", "k\u0430i", false},
		{"different handles", "kai", "mira", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotA, gotB := AuthorKey(tt.a), AuthorKey(tt.b)
			if same := gotA == gotB; same != tt.wantSameAs {
				t.Errorf("AuthorKey(%q)=%q, AuthorKey(%q)=%q: same=%v, want %v",
					tt.a, gotA, tt.b, gotB, same, tt.wantSameAs)
			}
		})
	}
}

func TestAuthorKeyPreservesDistinctness(t *testing.T) {
	// Normalisation must not collapse handles that are genuinely different.
	handles := []string{"kai", "kai_wr", "kai.wr", "kaiwr", "mira", "mira.hh", "k", ""}
	seen := map[string]string{}
	for _, h := range handles {
		k := AuthorKey(h)
		if prev, ok := seen[k]; ok {
			t.Errorf("AuthorKey collapsed %q and %q both to %q", prev, h, k)
		}
		seen[k] = h
	}
}

func TestMessageKeyIsStableAcrossRecapture(t *testing.T) {
	// The whole point of the key: the same message observed in a different
	// scroll pass, at a different time, in a different position, is the same
	// message. If this ever fails, re-ingest stops being a no-op and the token
	// budget blows up by the overlap factor.
	const (
		session = "bmiss:room_88214:2026-09-09"
		handle  = "kai_wr"
		text    = "i've been here every sunday since march, don't stop"
	)
	first := MessageKeyHex(session, handle, text, KindChat)
	second := MessageKeyHex(session, handle, text, KindChat)
	if first != second {
		t.Fatalf("key not deterministic: %q vs %q", first, second)
	}
	if len(first) != 16 {
		t.Errorf("wire key = %d chars, want 16", len(first))
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Errorf("wire key %q is not hex: %v", first, err)
	}
}

func TestMessageKeyDistinguishes(t *testing.T) {
	const (
		session = "bmiss:room_88214:2026-09-09"
		handle  = "kai"
		text    = "hello"
	)
	base := MessageKeyHex(session, handle, text, KindChat)

	differs := map[string]string{
		"other session": MessageKeyHex("bmiss:room_88214:2026-09-10", handle, text, KindChat),
		"other handle":  MessageKeyHex(session, "mira", text, KindChat),
		"other text":    MessageKeyHex(session, handle, "hello there", KindChat),
		"other kind":    MessageKeyHex(session, handle, text, KindJoin),
	}
	for name, got := range differs {
		if got == base {
			t.Errorf("%s produced the same key as the base message", name)
		}
	}
}

func TestMessageKeyResistsSeparatorForgery(t *testing.T) {
	// A handle containing the field separator must not be able to impersonate a
	// different (handle, text) split. The separator is a control character so it
	// cannot appear in real input, but the property is worth pinning.
	const session = "s"
	a := MessageKeyHex(session, "kai\x1fhello", "", KindChat)
	b := MessageKeyHex(session, "kai", "hello", KindChat)
	if a == b {
		t.Error("separator injection collided two distinct messages")
	}
}

func TestDedupeKeyPrefersPlatformID(t *testing.T) {
	// When a platform gives us a real message id, that id is a better identity
	// than any content hash: it survives a viewer editing nothing and saying the
	// same thing twice.
	m := Message{
		Platform:     PlatformTwitch,
		SourceID:     "b4f1-1234",
		AuthorHandle: "kai",
		Text:         "gg",
		Kind:         KindChat,
	}
	sameIDOtherText := m
	sameIDOtherText.Text = "completely different"

	if DedupeKey(m, "s1") != DedupeKey(sameIDOtherText, "s1") {
		t.Error("with a platform id present, the key must be derived from the id alone")
	}

	otherID := m
	otherID.SourceID = "b4f1-9999"
	if DedupeKey(m, "s1") == DedupeKey(otherID, "s1") {
		t.Error("different platform ids must produce different keys")
	}
}

func TestDedupeKeyFallsBackToContent(t *testing.T) {
	// Bmiss supplies no message id, so identity is content-derived.
	m := Message{
		Platform:     PlatformBmiss,
		AuthorHandle: "kai",
		Text:         "you sounded happier tonight",
		Kind:         KindChat,
	}
	if DedupeKey(m, "s1") != DedupeKey(m, "s1") {
		t.Fatal("content key is not deterministic")
	}
	if DedupeKey(m, "s1") == DedupeKey(m, "s2") {
		t.Error("the same text in a different session must be a different message")
	}
}

func TestWireKeyIsPrefixOfStoreKey(t *testing.T) {
	// The reader verifies a producer's msg_key rather than trusting it, which
	// only works if the two derivations agree.
	const (
		session = "bmiss:room_88214:2026-09-09"
		handle  = "mira.hh"
		text    = "okay that was actually perfect"
	)
	m := Message{Platform: PlatformBmiss, AuthorHandle: handle, Text: text, Kind: KindChat}

	store := DedupeKey(m, session)
	wire := MessageKeyHex(session, handle, text, KindChat)

	if got := hex.EncodeToString(store[:8]); got != wire {
		t.Errorf("wire key %q is not the hex of the store key's first 8 bytes (%q)", wire, got)
	}
}

func TestVerifyMessageKey(t *testing.T) {
	const (
		session = "bmiss:room_88214:2026-09-09"
		handle  = "kai"
		text    = "hello"
	)
	good := MessageKeyHex(session, handle, text, KindChat)

	if !VerifyMessageKey(good, session, handle, text, KindChat) {
		t.Error("a correctly derived key must verify")
	}
	if VerifyMessageKey("0000000000000000", session, handle, text, KindChat) {
		t.Error("a wrong key must not verify")
	}
	if VerifyMessageKey(good, session, handle, "hello ", KindChat) {
		t.Error("a key must not verify against different text")
	}
}
