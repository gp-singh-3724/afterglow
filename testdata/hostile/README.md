# Hostile-read fixtures

Recorded `submit_hostile_read` responses, keyed by the SHA-256 of the candidate
set they were recorded against — the same key the selection fixtures in
`testdata/llm/` use, so one prefilter change misses both at once. See
`../llm/README.md` for why the key is not negotiable.

## What a verdict is, and what it is not

A verdict says what a message **is**, read alone. It never says whether the
message may be **shown**. That decision is made in Go by `Admit`, using
attendance history the reviewer was never given:

- `session-recap.review.json` reports `get destroyed lmao` as
  `affectionate_trash_talk`.
- `Admit` lets it onto the wall because that handle has turned up to twenty of
  this channel's streams — and refuses the byte-identical line from a stranger,
  and refuses both from the top of the page.

That split is the whole reason ranking runs before the model.

## The labels themselves

The hand-labelled ground truth lives in
`testdata/bmiss/runs/session-09-hostile.expected.json`, not here. Read every
line of it by hand whenever the hostile-read logic changes.
