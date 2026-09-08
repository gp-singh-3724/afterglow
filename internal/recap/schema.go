// The output schema, and it is the whole argument of this package.
//
// THE SCHEMA CONTAINS ZERO FREE-TEXT FIELDS. Every string the model may return
// is either a member of a closed enum or an opaque candidate id matching
// candidateIDPattern. There is nowhere in the shape below to put an invented
// compliment, a paraphrase, or a "cleaned up" version of what a viewer said.
// Authoring is structurally impossible rather than prompt-discouraged, and
// TestSchemaHasNoFreeTextField walks this document to keep it that way — a
// future field that could carry prose fails the build.
//
// Why a strict tool with a FORCED tool_choice rather than structured outputs:
// forcing the tool removes the TEXT CHANNEL ENTIRELY. The only content the
// model can produce in the response is a schema-conformant tool call, so there
// is no assistant prose to accidentally render, log, or persist. The client
// additionally asserts that zero text blocks came back and never stores one.

package recap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
)

// SubmitRecapToolName is the forced tool. One tool, one call, one selection.
const SubmitRecapToolName = "submit_recap"

// candidateIDPattern is the only string shape in the schema that is not an
// enum. It names a line we sent; it cannot carry a sentence.
const candidateIDPattern = `^c[1-9][0-9]{0,3}$`

var candidateIDRE = regexp.MustCompile(candidateIDPattern)

// MaxCandidateID is the largest id the pattern can express. A candidate set
// larger than this cannot be addressed, so it is refused rather than truncated.
const MaxCandidateID = 9999

// PickReason is why a message was chosen. It is a closed enum, so "why" costs
// no free text — and none of these strings ever reaches the page: they are
// operator-facing, stored beside the quote for auditing a selection later.
type PickReason string

const (
	ReasonLongTimeRegular    PickReason = "long_time_regular"
	ReasonCameBack           PickReason = "came_back_after_absence"
	ReasonFirstTimeSpeaker   PickReason = "first_time_speaker"
	ReasonSpecificAndReal    PickReason = "specific_and_personal"
	ReasonNamedTheMoment     PickReason = "named_a_real_moment"
	ReasonQuietEncourage     PickReason = "quiet_encouragement"
	ReasonRoomAgreed         PickReason = "the_room_agreed"
	ReasonMadeTheRoomLaugh   PickReason = "made_the_room_laugh"
	ReasonThanksForSomething PickReason = "thanked_her_for_something"
)

var pickReasons = []string{
	string(ReasonLongTimeRegular), string(ReasonCameBack), string(ReasonFirstTimeSpeaker),
	string(ReasonSpecificAndReal), string(ReasonNamedTheMoment), string(ReasonQuietEncourage),
	string(ReasonRoomAgreed), string(ReasonMadeTheRoomLaugh), string(ReasonThanksForSomething),
}

// PeakKind is what made the peak a peak.
type PeakKind string

const (
	PeakRateSpike          PeakKind = "rate_spike"
	PeakCollectiveReaction PeakKind = "collective_reaction"
	PeakSharedJoke         PeakKind = "shared_joke"
	PeakMilestoneReaction  PeakKind = "milestone_reaction"
)

var peakKinds = []string{
	string(PeakRateSpike), string(PeakCollectiveReaction),
	string(PeakSharedJoke), string(PeakMilestoneReaction),
}

// ExclusionReason is why the model passed a candidate over.
//
// OPS-ONLY, and deliberately NOT PERSISTED. The list is carried in memory
// through hydration — it feeds the confabulation check and vetoes naming
// somebody whose every message was refused — and is then dropped with the rest
// of the request. Only rejection_count reaches the database.
//
// Not storing it is the safe direction and it is a choice, not an omission: a
// column of model-authored exclusion reasons is a retention question and a
// standing temptation, and "never surface hate, not even as a filtered count"
// applies to the reasons as much as to the messages. A list of "excluded:
// hostile x4" is exactly the thing PROJECT.md §6.3 forbids.
type ExclusionReason string

const (
	ExcludedSarcastic           ExclusionReason = "sarcastic"
	ExcludedBackhanded          ExclusionReason = "backhanded"
	ExcludedHostile             ExclusionReason = "hostile"
	ExcludedAboutSomeoneElse    ExclusionReason = "about_another_viewer"
	ExcludedOffTopic            ExclusionReason = "not_about_the_stream"
	ExcludedCopypasta           ExclusionReason = "spam_or_copypasta"
	ExcludedUnintelligible      ExclusionReason = "unintelligible"
	ExcludedSaidBetterElsewhere ExclusionReason = "said_better_by_someone_else"
)

var exclusionReasons = []string{
	string(ExcludedSarcastic), string(ExcludedBackhanded), string(ExcludedHostile),
	string(ExcludedAboutSomeoneElse), string(ExcludedOffTopic), string(ExcludedCopypasta),
	string(ExcludedUnintelligible), string(ExcludedSaidBetterElsewhere),
}

// WallMin and WallMax bound the wall. PROJECT.md §6.2 says 5-8; the schema
// floor is 4 so that a single hydration rejection does not put the model's
// answer outside its own schema on regeneration.
const (
	WallMin = 4
	WallMax = 8
)

// SubmitRecapSchema is the tool's input schema, as a JSON-Schema document.
//
// Built as map[string]any rather than as a struct so the walking test can
// traverse it generically: a test that only knows the fields it was told about
// cannot catch the field somebody adds later.
func SubmitRecapSchema() map[string]any {
	return object(
		map[string]any{
			"message_of_the_night": pickedQuoteSchema("The one message that gets the top of the page."),
			"wall": map[string]any{
				"type":        "array",
				"description": "The messages under the message of the night, best first.",
				"minItems":    WallMin,
				"maxItems":    WallMax,
				"items":       pickedQuoteSchema("One message on the wall."),
			},
			"peak": object(map[string]any{
				"anchor_id": candidateIDSchema("The candidate at the centre of the peak."),
				"kind": map[string]any{
					"type":        "string",
					"description": "What made the room peak.",
					"enum":        peakKinds,
				},
			}, "anchor_id", "kind"),
			"turn": map[string]any{
				"description": "Where chat went quiet and then erupted, or null if the session has no such turn. Null is a normal answer; inventing one is not.",
				"anyOf": []any{
					object(map[string]any{
						"quiet_bucket": bucketSchema("The bucket where chat went quiet."),
						"erupt_bucket": bucketSchema("The later bucket where it erupted."),
						"anchor_id":    candidateIDSchema("The candidate that best marks the eruption."),
					}, "quiet_bucket", "erupt_bucket", "anchor_id"),
					map[string]any{"type": "null"},
				},
			},
			"excluded": map[string]any{
				"type":        "array",
				"description": "Candidates deliberately passed over. Operator-facing only; never shown to anyone.",
				"items": object(map[string]any{
					"id": candidateIDSchema("The candidate passed over."),
					"why": map[string]any{
						"type":        "string",
						"description": "Why it was passed over.",
						"enum":        exclusionReasons,
					},
				}, "id", "why"),
			},
		},
		"message_of_the_night", "wall", "peak", "turn", "excluded",
	)
}

// object builds a closed object schema. additionalProperties is false on every
// object in this file without exception: an open object is a free-text field
// waiting to happen.
func object(props map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}

func pickedQuoteSchema(desc string) map[string]any {
	q := object(map[string]any{
		"id": candidateIDSchema("The candidate being quoted."),
		"reason": map[string]any{
			"type":        "string",
			"description": "Why this one. Chosen from the list; not written.",
			"enum":        pickReasons,
		},
	}, "id", "reason")
	q["description"] = desc
	return q
}

func candidateIDSchema(desc string) map[string]any {
	return map[string]any{
		"type":        "string",
		"description": desc,
		"pattern":     candidateIDPattern,
	}
}

func bucketSchema(desc string) map[string]any {
	return map[string]any{
		"type":        "integer",
		"description": desc,
		"minimum":     0,
	}
}

// --- the decoded selection ------------------------------------------------

// Selection is the tool input, decoded. Every field is an id or an enum.
type Selection struct {
	MessageOfTheNight PickedQuote    `json:"message_of_the_night"`
	Wall              []PickedQuote  `json:"wall"`
	Peak              PeakPick       `json:"peak"`
	Turn              *TurnPick      `json:"turn"`
	Excluded          []ExcludedPick `json:"excluded"`
}

// PickedQuote is one chosen candidate.
type PickedQuote struct {
	ID     string     `json:"id"`
	Reason PickReason `json:"reason"`
}

// PeakPick is the moment the room peaked.
type PeakPick struct {
	AnchorID string   `json:"anchor_id"`
	Kind     PeakKind `json:"kind"`
}

// TurnPick is the quiet-then-eruption moment, when there is one.
type TurnPick struct {
	QuietBucket int    `json:"quiet_bucket"`
	EruptBucket int    `json:"erupt_bucket"`
	AnchorID    string `json:"anchor_id"`
}

// ExcludedPick is one candidate the model passed over. Ops-only.
type ExcludedPick struct {
	ID  string          `json:"id"`
	Why ExclusionReason `json:"why"`
}

// DecodeSelection parses a tool input and re-checks it against the schema.
//
// A strict tool is validated server-side. This validates it again anyway,
// because "the server promised" is not a guarantee we can inspect, and because
// the id pattern is the only thing standing between an opaque reference and an
// arbitrary string arriving where an id is expected.
func DecodeSelection(raw []byte) (Selection, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	var s Selection
	if err := dec.Decode(&s); err != nil {
		return Selection{}, fmt.Errorf("%w: %v", ErrSchemaViolation, err)
	}
	if err := s.Validate(); err != nil {
		return Selection{}, err
	}
	return s, nil
}

// Validate checks the shape, the enums and the id pattern. It does NOT check
// that the ids were ones we sent — that is Hydrate's job, and it needs the map
// of what was actually sent to do it.
func (s Selection) Validate() error {
	if err := validateID(s.MessageOfTheNight.ID); err != nil {
		return err
	}
	if err := validateEnum("reason", string(s.MessageOfTheNight.Reason), pickReasons); err != nil {
		return err
	}
	if len(s.Wall) < WallMin || len(s.Wall) > WallMax {
		return fmt.Errorf("%w: wall has %d entries, schema allows %d to %d",
			ErrSchemaViolation, len(s.Wall), WallMin, WallMax)
	}
	for _, q := range s.Wall {
		if err := validateID(q.ID); err != nil {
			return err
		}
		if err := validateEnum("reason", string(q.Reason), pickReasons); err != nil {
			return err
		}
	}
	if err := validateID(s.Peak.AnchorID); err != nil {
		return err
	}
	if err := validateEnum("kind", string(s.Peak.Kind), peakKinds); err != nil {
		return err
	}
	if s.Turn != nil {
		if err := validateID(s.Turn.AnchorID); err != nil {
			return err
		}
		if s.Turn.QuietBucket < 0 || s.Turn.EruptBucket < 0 {
			return fmt.Errorf("%w: turn buckets must not be negative", ErrSchemaViolation)
		}
		// A turn is quiet THEN loud. The other order is not a turn, and letting
		// it through would put an arbitrary pair of buckets on the page.
		if s.Turn.QuietBucket >= s.Turn.EruptBucket {
			return fmt.Errorf("%w: turn erupts at bucket %d, which is not after the quiet bucket %d",
				ErrSchemaViolation, s.Turn.EruptBucket, s.Turn.QuietBucket)
		}
	}
	for _, e := range s.Excluded {
		if err := validateID(e.ID); err != nil {
			return err
		}
		if err := validateEnum("why", string(e.Why), exclusionReasons); err != nil {
			return err
		}
	}
	return nil
}

// ReturnedIDs is every candidate id the model named, including the ones it
// excluded. It is the denominator of the confabulation ratio: an invented id in
// the exclusion list is the same evidence as an invented id in a quote.
func (s Selection) ReturnedIDs() []string {
	out := make([]string, 0, 2+len(s.Wall)+len(s.Excluded))
	out = append(out, s.MessageOfTheNight.ID, s.Peak.AnchorID)
	for _, q := range s.Wall {
		out = append(out, q.ID)
	}
	if s.Turn != nil {
		out = append(out, s.Turn.AnchorID)
	}
	for _, e := range s.Excluded {
		out = append(out, e.ID)
	}
	return out
}

func validateID(id string) error {
	if !candidateIDRE.MatchString(id) {
		return fmt.Errorf("%w: %q is not a candidate id", ErrSchemaViolation, id)
	}
	return nil
}

func validateEnum(field, value string, allowed []string) error {
	for _, a := range allowed {
		if value == a {
			return nil
		}
	}
	return fmt.Errorf("%w: %q is not a permitted %s", ErrSchemaViolation, value, field)
}
