package recap

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
)

// hardDropReason reports why a message can never be quoted, or false if it can.
//
// Every rule here is blunt on purpose. These are cheap, they run before any
// judgement is applied, and each one removes a whole class of failure at zero
// model cost. A blunt rule drops some innocent messages; the alternative is a
// clever rule that lets one crafted insult onto a page in 44px type.
//
// It reads Norm, so it must run after S2. That is the stage order, and the
// stage order is the contract.
func hardDropReason(c Candidate, facts SessionFacts, cfg Config) (DropReason, bool) {
	if isBotHandle(c.AuthorKey, cfg) {
		return ReasonBotHandle, true
	}
	// Dropped, never truncated. Quoting a fragment of what someone said is a
	// provenance failure, so an oversize message leaves rather than shrinks.
	if len(c.Text) > cfg.MaxTextBytes {
		return ReasonOversize, true
	}
	if isEmoteOnly(c.Norm) {
		return ReasonEmoteOnly, true
	}
	if linkShape.MatchString(c.Norm) || bareDomainShape.MatchString(c.Norm) {
		return ReasonLinkShape, true
	}
	if emailShape.MatchString(c.Norm) || phoneShape.MatchString(c.Norm) {
		return ReasonContactShape, true
	}
	if mentionsThirdParty(c.Text, facts.StreamerKey) {
		return ReasonThirdPartyMention, true
	}
	if hasDeniedTerm(c.Norm, cfg) {
		return ReasonDenyTerm, true
	}
	return "", false
}

// Shape rules. A link, an email address or a phone number in a chat message is
// self-promotion, a scam or a doxx; none of the three is warmth, and all three
// are catastrophic printed under a streamer's name.
var (
	linkShape = regexp.MustCompile(`(?:https?://|www\.)\S`)
	// Common TLDs only. A bare-domain rule that accepted every TLD would eat
	// "that was fine.ok then"; this list is the ones self-promo actually uses.
	bareDomainShape = regexp.MustCompile(`[a-z0-9][a-z0-9-]*\.(?:com|net|org|io|tv|gg|live|xyz|ru|co|me|link|app|shop|info|biz)(?:[/?#]|\b)`)
	emailShape      = regexp.MustCompile(`[^\s@]+@[^\s@]+\.[a-z]{2,}`)
	// Seven or more digits with the usual separators. Short runs stay: "gg 10/10"
	// and "2019 was your best year" are not phone numbers.
	phoneShape = regexp.MustCompile(`\+?\d[\d\s().-]{5,}\d`)

	mentionShape = regexp.MustCompile(`@([^\s@]+)`)
)

// mentionsThirdParty reports whether the message at-mentions anyone other than
// the streamer.
//
// Blunt, boring, and it eliminates a whole class of "the quote insults another
// viewer" for free: "@mira.hh nobody asked you" is never a compliment about the
// stream, and nothing addressed at another viewer belongs on the streamer's
// page anyway. Mentions of the streamer herself are fine — most of the warmest
// messages are addressed to her.
//
// It reads Text rather than Norm and folds each mention with ingest.AuthorKey,
// which is the same folding the mentioned person's identity was stored under.
// That is what makes "@vi<zero-width>ctim" resolve to victim rather than to
// nobody: an adversary cannot hide a third-party mention behind an invisible.
func mentionsThirdParty(text, streamerKey string) bool {
	for _, m := range mentionShape.FindAllStringSubmatch(text, -1) {
		handle := strings.TrimRightFunc(m[1], func(r rune) bool {
			// Trailing punctuation belongs to the sentence, not the handle.
			return unicode.IsPunct(r) && r != '_' && r != '-'
		})
		if handle == "" {
			continue
		}
		if ingest.AuthorKey(handle) != streamerKey {
			return true
		}
	}
	return false
}

func isBotHandle(authorKey string, cfg Config) bool {
	for _, h := range defaultBotHandles {
		if authorKey == h {
			return true
		}
	}
	for _, h := range cfg.ExtraBotHandles {
		if authorKey == ingest.AuthorKey(h) {
			return true
		}
	}
	return false
}

// defaultBotHandles is matched exactly, not by a "ends in bot" suffix rule.
//
// A suffix rule silently deletes a viewer called "robot" or "abbot", and
// deleting a real warm message is the exact failure this product exists to
// prevent. Bots are a short, known, per-channel-extensible list instead.
var defaultBotHandles = []string{
	"nightbot", "streamelements", "streamlabs", "moobot",
	"fossabot", "wizebot", "botisimo", "sery_bot",
}

// hasDeniedTerm reports whether the message contains a term from the slur deny
// list.
//
// The list is not overridable from a channel's JSONB config — only extensible.
// An operator config that could shrink it is one bad JSON edit away from
// surfacing hate to a streamer, and "never surface hate" is not a tunable.
//
// Matching is substring, against a further-folded key (see denyKey), because
// the input is adversarial: "n1gg3r" and "n.i.g.g.e.r" are the same word. The
// cost is a false drop on a word that happens to contain one of these as a
// substring. That is the direction we want to be wrong in.
func hasDeniedTerm(norm string, cfg Config) bool {
	key := denyKey(norm)
	if key == "" {
		return false
	}
	for _, term := range defaultDenyTerms {
		if strings.Contains(key, term) {
			return true
		}
	}
	for _, term := range cfg.ExtraDenyTerms {
		if t := denyKey(strings.ToLower(term)); t != "" && strings.Contains(key, t) {
			return true
		}
	}
	return false
}

// denyKey folds a normalised string down to bare letters, mapping the common
// leet substitutions first so the digits become the letters they stand in for.
// Everything else is discarded, which is what collapses "n i g g e r" and
// "n.i.g.g.e.r" onto one string.
func denyKey(norm string) string {
	var b strings.Builder
	b.Grow(len(norm))
	for _, r := range norm {
		switch r {
		case '1', '!', '|':
			r = 'i'
		case '3':
			r = 'e'
		case '0':
			r = 'o'
		case '4', '@':
			r = 'a'
		case '5', '$':
			r = 's'
		case '7':
			r = 't'
		}
		if unicode.IsLetter(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// defaultDenyTerms is deliberately short and unambiguous. Each entry is safe as
// a substring of the letters-only key: nothing here fires on an ordinary word,
// which is why the shorter and more collidable slurs are handled by the
// hostile-read pass instead of by a substring match.
//
// Terms are written post-fold: Normalize has already collapsed runs of three or
// more, so "niggggger" arrives as "nigger".
var defaultDenyTerms = []string{
	"nigger", "nigga", "faggot", "tranny", "retard", "kike", "chink", "wetback",
}
