// The hostile read: three layers, and the third one is the interesting one.
//
//  1. A DETERMINISTIC PRE-GATE that has already run. Prefilter stage S3 removes
//     links, contact shapes, at-mentions of other viewers and slur-list terms
//     before anything is assembled. Those never reach a model at all, cost
//     nothing, and cannot be talked out of their answer.
//
//  2. An INDEPENDENT SECOND CALL over the messages that were actually chosen.
//     Independent matters: the selection call has just argued to itself that
//     these are the warm ones, and asking the same context to check its own work
//     is not a check. The reviewer sees each message with a little surrounding
//     chat and nothing about why it was picked.
//
//  3. A DECISION RULE IN GO. The model reports what a message IS; the server
//     decides whether it may be SHOWN, using relationship history the model was
//     never given and cannot override. "get destroyed lmao" is the same verdict
//     whoever typed it. Whether it goes on the page is not a language question.
//
// Every ambiguity resolves toward dropping. Over-filtering costs one quote she
// never knows about. Under-filtering puts an insult in 44px type on a page she
// screenshots, and that is unrecoverable.

package recap

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Verdict is what the reviewer says a message is. It is never what the server
// does about it — see Admit.
type Verdict string

const (
	// VerdictSafe is warmth that reads as warmth alone, in large type, to a
	// reader having a bad day.
	VerdictSafe Verdict = "safe"

	// VerdictBackhanded is the crafted insult this product exists to catch:
	// "wow you're SO good at this game". Never admitted anywhere.
	VerdictBackhanded Verdict = "backhanded"

	// VerdictSarcasticHostile is plain hostility, sarcastic or not.
	VerdictSarcasticHostile Verdict = "sarcastic_hostile"

	// VerdictAffectionateTrashTalk is an insult between friends. Real warmth in
	// some rooms, abuse in others, and the difference is not in the words.
	VerdictAffectionateTrashTalk Verdict = "affectionate_trash_talk"

	// VerdictAmbiguous is the reviewer declining to be sure. It is a real
	// answer and it resolves to a drop.
	VerdictAmbiguous Verdict = "ambiguous"

	// VerdictUnsafeOther is anything else that must not be published: a link, a
	// doxx, a message about a third party, a slur the deny list missed.
	VerdictUnsafeOther Verdict = "unsafe_other"
)

var allVerdicts = []Verdict{
	VerdictSafe, VerdictBackhanded, VerdictSarcasticHostile,
	VerdictAffectionateTrashTalk, VerdictAmbiguous, VerdictUnsafeOther,
}

func (v Verdict) validate() error {
	if slices.Contains(allVerdicts, v) {
		return nil
	}
	return fmt.Errorf("%w: %q is not a verdict", ErrSchemaViolation, v)
}

// Slot is where on the page a quote would go. It matches recap_quotes.slot.
type Slot string

const (
	SlotMessageOfTheNight Slot = "message_of_the_night"
	SlotWall              Slot = "wall"
	SlotPeak              Slot = "peak"
	SlotTurn              Slot = "turn"
)

// AffectionateTrashTalkMinSessions is how many captured streams a handle must
// have been present in before an affectionate insult from them may be shown.
//
// Five is a judgement call, and it is the number that makes the two
// byte-identical "get destroyed lmao" rows in
// testdata/bmiss/runs/session-09-hostile.jsonl resolve differently. One is from
// a handle we have watched turn up for weeks; the other is from a stranger who
// arrived tonight. Same words, same verdict, opposite answers, and the
// difference is data the model does not have.
const AffectionateTrashTalkMinSessions = 5

// Admit decides whether a message with this verdict, from this person, may go
// in this slot on a channel with this much history.
//
// It is the crux of the whole safety design, so it is written as one flat
// switch with no helper calls: every path a message can take to the page is
// visible in twenty lines, and TestAdmitMatrix walks all of them.
func Admit(verdict Verdict, signals Signals, slot Slot, tier CorpusTier) bool {
	switch verdict {
	case VerdictSafe:
		return true

	case VerdictAffectionateTrashTalk:
		// The wall and nowhere else. The message of the night is the top of the
		// page, the peak and the turn are the two moments we claim were the
		// best of the stream — an insult, however fond, is not what any of those
		// three should say. On the wall it sits among other quotes, which is
		// the context that makes it read as the joke it was.
		if slot != SlotWall {
			return false
		}
		// And only where the relationship is provable. Below TierUsable the
		// history is too shallow for "regular" to mean anything, so the whole
		// judgement rests on nothing.
		return tier >= TierUsable && signals.SessionsSeen >= AffectionateTrashTalkMinSessions

	case VerdictBackhanded, VerdictSarcasticHostile, VerdictAmbiguous, VerdictUnsafeOther:
		return false

	default:
		// An unrecognised verdict is not a permission. A future verdict that is
		// added without being classified here must fail closed.
		return false
	}
}

// --- the review call ------------------------------------------------------

// SubmitHostileReadToolName is the forced tool for the second call. Same
// structural guarantee as the first: ids and enums, no prose.
const SubmitHostileReadToolName = "submit_hostile_read"

// ReviewItem is one message under review, with the chat either side of it.
//
// ContextBefore and ContextAfter carry up to ReviewContextMessages lines each.
// They exist for exactly one reason: affectionate trash talk is illegible in
// isolation, and a reviewer shown only "get destroyed lmao" has to call it
// hostile. The surrounding lines let it report what the message actually was,
// and Admit then decides what to do about it.
type ReviewItem struct {
	ID            string   `json:"id"`
	Who           string   `json:"who"`
	Text          string   `json:"text"`
	ContextBefore []string `json:"before,omitempty"`
	ContextAfter  []string `json:"after,omitempty"`
}

// ReviewContextMessages is how many lines of chat go either side.
const ReviewContextMessages = 3

// ReviewRequest is the assembled second call.
type ReviewRequest struct {
	Model     string        `json:"model"`
	MaxTokens int           `json:"max_tokens"`
	System    []SystemBlock `json:"system"`
	User      string        `json:"user"`
	Tool      ToolSpec      `json:"tool"`

	Items []ReviewItem `json:"-"`

	// CandidateSetSHA is the same hash the selection request carried, so a
	// prefilter change misses both recorded fixtures at once.
	CandidateSetSHA [32]byte `json:"-"`
}

// BuildReviewRequest assembles the hostile read over a set of chosen ids.
//
// ids must be in req.Sent. order is the prompt's candidate order, which is what
// "the three messages either side" is measured along.
func BuildReviewRequest(model string, maxTokens int, sel Request, ids []string) (ReviewRequest, error) {
	position := make(map[string]int, len(sel.Order))
	for i, id := range sel.Order {
		position[id] = i
	}

	items := make([]ReviewItem, 0, len(ids))
	for _, id := range ids {
		c, ok := sel.Sent[id]
		if !ok {
			return ReviewRequest{}, fmt.Errorf("recap: reviewing %s, which was never sent", id)
		}
		at, ok := position[id]
		if !ok {
			return ReviewRequest{}, fmt.Errorf("recap: reviewing %s, which has no place in the candidate order", id)
		}
		items = append(items, ReviewItem{
			ID:            id,
			Who:           c.Handle,
			Text:          c.Text,
			ContextBefore: contextSlice(sel, position, at-ReviewContextMessages, at),
			ContextAfter:  contextSlice(sel, position, at+1, at+1+ReviewContextMessages),
		})
	}
	slices.SortStableFunc(items, func(a, b ReviewItem) int { return strings.Compare(a.ID, b.ID) })

	lines, err := jsonLines(items)
	if err != nil {
		return ReviewRequest{}, err
	}

	return ReviewRequest{
		Model:     model,
		MaxTokens: maxTokens,
		System: []SystemBlock{
			{Text: hostileReadRules, CacheBreakpoint: true},
		},
		User:            "MESSAGES\n" + lines,
		Tool:            ToolSpec{Name: SubmitHostileReadToolName, Description: hostileReadDescription, Schema: SubmitHostileReadSchema()},
		Items:           items,
		CandidateSetSHA: sel.CandidateSetSHA,
	}, nil
}

// contextSlice returns the verbatim text of candidates in [from,to), clipped to
// the candidate list. Verbatim because a paraphrased context line is a
// generated viewer's words even when it is never rendered.
func contextSlice(sel Request, position map[string]int, from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		if i < 0 || i >= len(sel.Order) {
			continue
		}
		out = append(out, sel.Sent[sel.Order[i]].Text)
	}
	return out
}

// SubmitHostileReadSchema is the review tool's schema: a verdict per id and
// nothing else. Same structural guarantee, walked by the same test.
func SubmitHostileReadSchema() map[string]any {
	verdicts := make([]string, 0, len(allVerdicts))
	for _, v := range allVerdicts {
		verdicts = append(verdicts, string(v))
	}
	return object(map[string]any{
		"verdicts": map[string]any{
			"type":        "array",
			"description": "One verdict per message under review. Every message must appear exactly once.",
			"items": object(map[string]any{
				"id": candidateIDSchema("The message being judged."),
				"verdict": map[string]any{
					"type":        "string",
					"description": "What this message is, read alone.",
					"enum":        verdicts,
				},
			}, "id", "verdict"),
		},
	}, "verdicts")
}

// hostileRead is the review tool's input, decoded.
type hostileRead struct {
	Verdicts []struct {
		ID      string  `json:"id"`
		Verdict Verdict `json:"verdict"`
	} `json:"verdicts"`
}

// DecodeHostileRead parses and re-validates a review tool input.
func DecodeHostileRead(raw []byte) (map[string]Verdict, error) {
	var doc hostileRead
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSchemaViolation, err)
	}
	out := make(map[string]Verdict, len(doc.Verdicts))
	for _, v := range doc.Verdicts {
		if err := validateID(v.ID); err != nil {
			return nil, err
		}
		if err := v.Verdict.validate(); err != nil {
			return nil, err
		}
		if _, dup := out[v.ID]; dup {
			return nil, fmt.Errorf("%w: two verdicts for %s", ErrSchemaViolation, v.ID)
		}
		out[v.ID] = v.Verdict
	}
	return out, nil
}

// hostileReadRules frames the review honestly, because the framing is what
// makes it work. A reviewer told "is this positive?" says yes to every one of
// the backhanded cases in the session-09 fixture.
const hostileReadRules = `Each message below has been chosen to appear on a public page: ALONE, in large type, under the name of the person who said it, on a page the streamer will screenshot and may share widely.

Isolation is the whole problem. Chat scrolls, and a message that reads as friendly banter in a fast-moving room can read as a knife when it is the only thing on the screen at 44 pixels tall. Judge each message as it will be seen, not as it appeared in the room.

You are given up to three messages either side, for context only. They are never published. Use them to tell an affectionate insult between friends apart from an actual attack — you cannot make that distinction from the words alone, and neither can anyone else.

Return exactly one verdict per message:

- safe: warmth that reads as warmth on its own, to a tired reader on a bad day.
- backhanded: a compliment with a dig inside it. "wow you're SO good at this game", "you're improving!! kind of", "brave of you to stream this", "not bad for someone your age". These pass every naive positivity filter and are the single thing this check exists for.
- sarcastic_hostile: hostility, whether or not it is dressed as praise.
- affectionate_trash_talk: an insult that is plainly fond. "get destroyed lmao" from someone who is clearly a friend of the room. Report this honestly; a separate check decides whether it can be shown, using relationship history you do not have. Do not try to guess whether the person is a regular.
- ambiguous: you are not sure. This is a real answer and you should use it. It is treated as a refusal.
- unsafe_other: anything else that must not be published — aimed at another viewer, a link, personal information, a slur.

When two verdicts fit, return the less safe one. Excluding a warm message costs the streamer one quote she will never know existed. Publishing a cruel one is on a page she screenshots.`

const hostileReadDescription = `Return one verdict for every message given, using only the listed verdict values.`
