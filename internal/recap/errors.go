package recap

import "errors"

// The failure vocabulary of the model-facing half of the pipeline.
//
// Every one of these is a REFUSAL TO PUBLISH, not a degradation. A recap that
// cannot prove what it is quoting is a logged failure and no page at all; that
// is the whole difference between this product and one that occasionally puts
// words in a viewer's mouth.
var (
	// ErrChannelCapExceeded means more channels are being watched than the
	// deployment allows. It is checked before any work starts, because a cost
	// cap that is checked afterwards is a number in a doc.
	ErrChannelCapExceeded = errors.New("recap: watched-channel cap exceeded")

	// ErrChannelNotWatched means the session belongs to a channel nobody is
	// paying for. Not an error in the data — a reason not to spend money.
	ErrChannelNotWatched = errors.New("recap: session belongs to a channel that is not watched")

	// ErrRecapAlreadyPublished means the session already has an approved recap.
	// Regenerating one silently would change a page somebody has already shared.
	ErrRecapAlreadyPublished = errors.New("recap: session already has a published recap")

	// ErrPromptTooLarge means the assembled request exceeds HardRequestCeiling.
	// The prefilter's estimate is taken over a smaller serialisation than the
	// one actually sent, so the assembled bytes are measured again here and
	// this is the check that binds.
	ErrPromptTooLarge = errors.New("recap: assembled request exceeds the hard request ceiling")

	// ErrTooManyCandidates means the candidate set cannot be addressed by the
	// schema's id space (c1..c9999). Sending more than the ids can name would
	// leave candidates the model can read and cannot cite.
	ErrTooManyCandidates = errors.New("recap: more candidates than the id space can name")

	// ErrNoToolCall means the response carried no submit_recap call. With a
	// forced tool choice that should be impossible, which is exactly why it is
	// checked rather than assumed.
	ErrNoToolCall = errors.New("recap: response contained no tool call")

	// ErrTextBlockReturned means the response carried a text block. Forcing the
	// tool is supposed to remove the text channel entirely; if one appears, the
	// guarantee this design rests on has been broken and nothing is persisted.
	ErrTextBlockReturned = errors.New("recap: response contained a text block")

	// ErrTruncatedSelection means the response stopped on max_tokens. A
	// truncated tool input is an incomplete selection, and half a recap is
	// never published.
	ErrTruncatedSelection = errors.New("recap: response was truncated before the selection was complete")

	// ErrSchemaViolation means the returned tool input did not match the schema
	// after all: an unknown enum value, or an id that is not c1..c9999. Strict
	// tools are validated server-side; this is the check that does not trust
	// that.
	ErrSchemaViolation = errors.New("recap: tool input does not match the submit_recap schema")

	// ErrConfabulated means too many of the ids the model returned did not
	// survive verification. Past that point the selection is not a judgement
	// over our candidates, and none of it can be trusted — including the parts
	// that happened to verify.
	ErrConfabulated = errors.New("recap: too many returned ids failed verification")

	// ErrNothingSurvived means no message survived hydration and the hostile
	// read. Nothing to publish is not a thin page; it is no page.
	ErrNothingSurvived = errors.New("recap: no quote survived verification")

	// ErrFixtureMiss means a recorded response was asked for against a
	// candidate set it was not recorded against. It is loud on purpose: a
	// silent fallback would let a prefilter change validate itself against a
	// stale answer.
	ErrFixtureMiss = errors.New("recap: no recorded response for this candidate set")

	// ErrNoAPIKey means the real client was constructed without credentials.
	ErrNoAPIKey = errors.New("recap: no Anthropic API key configured")
)
