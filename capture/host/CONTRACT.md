# Bmiss capture → Afterglow JSONL contract

**Version 1.** This file is the source of truth. `internal/ingest/bmiss/record.go`
is its Go transcription and the two must not drift — a change here is a change
there, in the same commit.

The producer is the capture side: first `capture/host/dump_loop.py` (crude,
`uiautomator dump` on a loop), later the Kotlin accessibility service. Swapping
producers changes only the `capture_tool` field.

---

## Why the file looks like this

Bmiss chat is **scroll-and-dump**, not a live feed. A capture pass starts at the
bottom of the chat list and scrolls *upward*, so successive dumps within a pass
contain **older** messages, not newer ones. That inversion is the single most
error-prone thing about this format, so the contract removes it from the reader's
hands: the capture side, which holds every dump of a pass in memory and knows
where they overlap, emits the stitched order itself in `pass_end.order`.

The reader merges passes by `msg_key` and takes ordering from those arrays. It
never reasons about scroll direction.

---

## File rules

- UTF-8, LF line endings, one JSON object per line, no BOM.
- **Max line length 64 KiB.** A longer line is a reject, never a truncation.
- The **first line MUST be `run_start`**.
- The last line SHOULD be `run_end`. A file without one is a crashed run, is
  **valid**, and the reader MUST accept it. Crashed runs are exactly the data we
  most need.
- Written as `run-<run_id>.jsonl.partial`, fsync'd, then **atomically renamed** to
  `run-<run_id>.jsonl`. The reader only ever opens `*.jsonl`. A leftover
  `.partial` means the capture died mid-write and is ingested only with an
  explicit flag.
- A file is never rewritten or edited after rename. `run-<run_id>.sha256` is
  written alongside it.
- Readers **ignore unknown fields** (forward compatible) but **reject unknown
  `type` values and unknown `v` majors** (fail loud). Adding a field is safe;
  changing a meaning requires bumping `v`.

### Identity

`run_id` — `r-YYYYMMDDTHHMMSSZ-<6 lowercase hex>`, e.g. `r-20260908T193015Z-a91f3c`.
One per capture run. A watchdog restart starts a new run.

`session_id` — the **stream** identity, stable across emulator restarts and
multiple runs: `bmiss:<room_id>:<YYYY-MM-DD>` when a room id is readable from the
UI, else `bmiss:<streamer_handle>:<YYYY-MM-DD>`. The date is the stream's local
date in `device_tz`. Stitching several runs into one session is the reader's job:
same `session_id`, different `run_id`.

### Time

`at` / `captured_at` are RFC3339 **UTC with milliseconds, always `Z`**:
`2026-09-08T19:34:02.417Z`.

`device_tz` (IANA, e.g. `Asia/Kolkata`) appears once in `run_start`.

`app_ts` is the string the app displayed, **verbatim and unparsed** — `"19:34"`,
`"2分钟前"`, or `null`. Capture never normalises it. Guessing at a displayed time
is authoring.

> **Provenance rule.** If `app_ts` is null, `captured_at` is a *capture* time, not
> a *send* time, and may be up to one pass-interval later than the message.
> Relative ordering is trustworthy; absolute wall-clock is not. The reader sets
> `sent_at_exact = false` and `sessions.timing_quality = 'approximate'`, and the
> recap page omits "peak moment" and "the turn" for such a session rather than
> inferring them.

---

## Record types

`run_start` · `pass_start` · `row` · `pass_end` · `run_end` · `note`

### `run_start` — line 1, exactly once

| Field | Req | Meaning |
|---|---|---|
| `v` | ✔ | schema major, currently `1` |
| `type` | ✔ | `"run_start"` |
| `run_id` | ✔ | |
| `at` | ✔ | RFC3339 UTC ms |
| `session_id` | ✔ | |
| `target_handle` | ✔ | the streamer whose room we are in — the channel key |
| `capture_tool` | ✔ | `"crude-uiautomator"` \| `"crude-instrumentation"` \| `"a11y-service"` \| `"manual"` |
| `tool_version` | ✔ | git short sha or versionName |
| `profile_id` | ✔ | selector profile in force, e.g. `"bmiss-3.4.1-a"` |
| `key_version` | ✔ | int, currently `1` |
| `device` | ✔ | `{avd, android_api, model, screen_w, screen_h, density}` |
| `device_tz` | ✔ | IANA |
| `app` | ✔ | `{package, version_name, version_code}` |
| `notes` | ✔ | `[string]`, e.g. `["late_start"]` |

`capture_tool: "manual"` exists so hand-transcribed comments can be replayed
through the real ingest path and become permanent fixtures.

### `pass_start`

| Field | Req | Meaning |
|---|---|---|
| `v`, `type`, `run_id`, `at` | ✔ | |
| `pass_seq` | ✔ | 0-based within the run |
| `trigger` | ✔ | `"startup_proof"` \| `"periodic"` \| `"final"` \| `"manual"` \| `"retry"` |
| `anchor_ok` | ✔ | room anchor verified before this pass |

### `row` — the payload

| Field | Req | Rules |
|---|---|---|
| `v`, `type`, `run_id`, `session_id` | ✔ | |
| `pass_seq` | ✔ | int |
| `dump_seq` | ✔ | monotonic across the whole run |
| `row_index` | ✔ | 0 = topmost row in this dump = oldest visible |
| `msg_key` | ✔ | 16 lowercase hex, see below |
| `key_version` | ✔ | int |
| `handle` | ✔ | byte-exact as displayed; `""` if unknown |
| `handle_confidence` | ✔ | `"exact"` \| `"split"` \| `"unknown"` |
| `text` | ✔ | **byte-exact** concatenation of the row's text nodes; may be `""` |
| `text_source` | ✔ | `"node_text"` \| `"content_description"` |
| `inline` | ✔ | `[{kind:"emote"\|"image", desc, at}]`; `[]` if none |
| `badges` | ✔ | `[string]` level/VIP/fan-club badges; `[]` if none |
| `row_kind` | ✔ | `"message"` \| `"join"` \| `"gift"` \| `"like"` \| `"system"` \| `"unknown"` |
| `app_ts` | ✔ | verbatim as displayed, or `null` |
| `captured_at` | ✔ | RFC3339 UTC ms |
| `truncated` | ✔ | bool |
| `node_path` | – | debugging aid, ≤200 chars |
| `profile_id` | ✔ | |
| `locator_level` | ✔ | `1` \| `2` \| `3` — which fallback found the chat list |

Five rules that are hard boundaries, not style:

1. **`text` is byte-exact.** No trimming, no unescaping, no emoji substitution,
   no normalisation. Emotes go in `inline[]` with codepoint offsets and are
   **never spliced into `text`** — injecting `[emoji]` would make the recap page
   render a string no viewer ever typed.
2. **`text_source`.** A `contentDescription` is written by the *app*, not the
   viewer, so a row sourced from one is permanently non-quotable. **Never
   synthesise words to fill `text`.** An empty `text` with a non-empty `inline`
   is a legitimate emote-only message.
3. **`handle_confidence`.** If the app renders `handle: message` as one
   span-styled TextView, accessibility flattens it and capture colon-splits →
   `"split"`. If neither a handle nor a split is recoverable → `"unknown"`, and
   such rows are ineligible for **quoting and for relationship scoring**.
4. **`row_kind`.** `join` rows are the only attendance signal Bmiss gives us for
   viewers who never speak, so capture them — but everything except `"message"`
   is **scoring input only** and must never reach the model or the page as
   something someone said.
5. **`truncated`.** If a text node ends in an ellipsis, say so. A half-sentence
   quoted in 44px type is a provenance violation.

### `pass_end`

| Field | Req | Meaning |
|---|---|---|
| `v`, `type`, `run_id`, `at` | ✔ | |
| `pass_seq` | ✔ | |
| `stop_reason` | ✔ | `"top_reached"` \| `"no_movement"` \| `"overlap_anchor"` \| `"step_cap"` \| `"time_cap"` \| `"error"` \| `"anchor_missing"` |
| `steps`, `dumps`, `rows` | ✔ | ints |
| `unique_keys`, `distinct_handles` | ✔ | ints |
| `reached_room_start` | ✔ | bool — `true` means this session is complete, not merely sampled |
| `gaps` | ✔ | `[{after_key, before_key}]` — where the stitch is unproven |
| `order` | ✔ | `[msg_key]`, **oldest → newest**, stitched capture-side |
| `quality` | ✔ | `{handle_nonempty_pct, text_nonempty_pct, median_text_len}` |

### `run_end`

`reason` ∈ `"stream_ended"` \| `"operator_stop"` \| `"watchdog_restart"` \|
`"crash_recovered"` \| `"error"`, plus
`counts {passes, dumps, rows, unique_keys, distinct_handles}`.

### `note`

`level` ∈ `info|warn|error`; `code` ∈ `dump_idle_timeout` \| `chat_list_not_found`
\| `anchor_missing` \| `app_not_foreground` \| `zero_rows` \| `ambiguous_chat_list`
\| `low_quality` \| `disk_low` \| `adb_lost` \| `heartbeat`; plus `message` and an
optional `data` object. Notes land in `ingest_runs.notes` and never become
messages.

---

## The message key

One derivation, two implementations (Python/Kotlin producer, Go reader), shared
golden vectors in `testdata/bmiss/msgkey_golden.json`.

```
digest  = sha256(session_id ‖ 0x1F ‖ handle ‖ 0x1F ‖ text ‖ 0x1F ‖ row_kind)
msg_key = hex(digest[0:8])        # 16 lowercase hex characters, on the wire
```

`key_version = 1`. `0x1F` is the ASCII unit separator: a control character, so it
cannot occur in a handle or in message text and cannot be used to forge a
collision by embedding a separator in a field.

The reader stores `digest[0:16]` as `messages.dedupe_key` and **verifies** that
the producer's `msg_key` equals `hex(digest[0:8])` — it does not trust the
supplied key. A mismatch means the producer and reader disagree about the
derivation (an encoding bug, a stale capture build, or a `key_version` bump that
was not carried across) and is a reject reason, never something to repair.

Note the inputs are exactly what the capture side can see **without implementing
any normalisation of its own** — the raw displayed `handle`, not a folded one.
That is what lets a Python producer, a Kotlin producer and the Go reader all
compute the same value. Handle folding happens later and only for identity and
scoring; two spellings of one handle are two distinct rows here, which is
correct, because they are two distinct things that appeared on screen.

**Position and capture time are deliberately excluded.** Including either would
make the same message hash differently in every dump, which defeats the entire
point — the key exists so that re-scrolling the same chat produces identical keys
and re-ingest is a no-op.

**Accepted cost:** a viewer who says the identical thing twice in one session
collapses to one row. In a scroll-and-dump world there is no way to distinguish
"said it twice" from "captured it twice", so the design does not pretend to.
Message counts are therefore *distinct*-message counts, which under-counts
copypasta spammers — the direction we want.

If reconnaissance finds a real per-message timestamp (R5) or a stable list-item
id (R7), add it to the derivation and **bump `key_version`**. The field exists so
the reader can handle both.

---

## Capture never dedupes

Capture emits every row it sees, in every dump, in every pass. Three reasons:

- a genuine repeat is real data, not noise;
- on-device dedupe hides breakage — a broken extractor that emits nothing looks
  identical to a perfectly deduped run;
- Postgres deduping a few hundred thousand rows is nothing.

Be honest about the volume this implies: ~10k real messages × ~10 passes × ~60%
overlap ≈ **200k–400k raw rows, 50–120 MB of JSONL per stream.**

> **Reader requirement.** Dedupe on `msg_key` must complete *before* the recap
> prefilter runs, or the ≤50k-token budget is blown by roughly 30×.

---

## Worked example

```jsonl
{"v":1,"type":"run_start","run_id":"r-20260908T193015Z-a91f3c","at":"2026-09-08T19:30:15.002Z","session_id":"bmiss:room_88214:2026-09-09","target_handle":"anaya","capture_tool":"crude-uiautomator","tool_version":"4858dce","profile_id":"bmiss-3.4.1-a","key_version":1,"device":{"avd":"afterglow-bmiss","android_api":36,"model":"Pixel 6","screen_w":1080,"screen_h":2400,"density":420},"device_tz":"Asia/Kolkata","app":{"package":"com.beishijie.bmiss","version_name":"3.4.1","version_code":3410},"notes":[]}
{"v":1,"type":"pass_start","run_id":"r-20260908T193015Z-a91f3c","at":"2026-09-08T19:33:20.118Z","pass_seq":0,"trigger":"startup_proof","anchor_ok":true}
{"v":1,"type":"row","run_id":"r-20260908T193015Z-a91f3c","session_id":"bmiss:room_88214:2026-09-09","pass_seq":0,"dump_seq":0,"row_index":4,"msg_key":"3f0a7c1d9e42b6a8","key_version":1,"handle":"kai_wr","handle_confidence":"exact","text":"i've been here every sunday since march, don't stop","text_source":"node_text","inline":[],"badges":["Lv.18","fanclub"],"row_kind":"message","app_ts":null,"captured_at":"2026-09-08T19:33:20.402Z","truncated":false,"node_path":"FrameLayout/RecyclerView[id=rv_chat]/LinearLayout[4]/TextView[1]","profile_id":"bmiss-3.4.1-a","locator_level":1}
{"v":1,"type":"row","run_id":"r-20260908T193015Z-a91f3c","session_id":"bmiss:room_88214:2026-09-09","pass_seq":0,"dump_seq":0,"row_index":5,"msg_key":"b71e004c2aa9f318","key_version":1,"handle":"mira.hh","handle_confidence":"split","text":"okay that was actually perfect ","text_source":"node_text","inline":[{"kind":"emote","desc":"heart_eyes","at":30}],"badges":[],"row_kind":"message","app_ts":null,"captured_at":"2026-09-08T19:33:20.402Z","truncated":false,"node_path":"FrameLayout/RecyclerView[id=rv_chat]/LinearLayout[5]/TextView[0]","profile_id":"bmiss-3.4.1-a","locator_level":1}
{"v":1,"type":"row","run_id":"r-20260908T193015Z-a91f3c","session_id":"bmiss:room_88214:2026-09-09","pass_seq":0,"dump_seq":0,"row_index":6,"msg_key":"ce55931f7b20d4aa","key_version":1,"handle":"tobi_09","handle_confidence":"exact","text":"","text_source":"node_text","inline":[],"badges":[],"row_kind":"join","app_ts":null,"captured_at":"2026-09-08T19:33:20.402Z","truncated":false,"node_path":"FrameLayout/RecyclerView[id=rv_chat]/LinearLayout[6]/TextView[0]","profile_id":"bmiss-3.4.1-a","locator_level":1}
{"v":1,"type":"pass_end","run_id":"r-20260908T193015Z-a91f3c","at":"2026-09-08T19:35:41.887Z","pass_seq":0,"stop_reason":"top_reached","steps":63,"dumps":63,"rows":812,"unique_keys":494,"distinct_handles":61,"reached_room_start":true,"gaps":[],"order":["3f0a7c1d9e42b6a8","b71e004c2aa9f318","ce55931f7b20d4aa"],"quality":{"handle_nonempty_pct":0.97,"text_nonempty_pct":0.88,"median_text_len":24}}
{"v":1,"type":"run_end","run_id":"r-20260908T193015Z-a91f3c","at":"2026-09-08T22:41:02.556Z","reason":"stream_ended","counts":{"passes":10,"dumps":214,"rows":12904,"unique_keys":3112,"distinct_handles":214}}
```

*The package name, room id, resource ids and version numbers above are
placeholders pending reconnaissance (R1, R9). Everything else is real contract.*

---

## Reader reject policy

Each rejected line records `{line, reason, prefix}` (first 200 bytes) into
`ingest_runs.rejects` and logs at WARN. Reject reasons: invalid JSON; unknown
`type`; unknown `v` major; missing `run_start` header; line > 64 KiB; missing or
empty `handle` on a `row` with `handle_confidence != "unknown"`; unparseable
timestamp; `msg_key` not 16 hex chars; `msg_key` disagreeing with the recomputed
derivation.

- **≤1% rejects** → commit, `status='partial'`.
- **>1% rejects** → roll back the whole file, insert nothing, `status='failed'`,
  and return an error naming the top reasons.

A systematic capture regression must not quietly half-fill the database. Nothing
is ever guessed, defaulted, or repaired.

### The torn final line

One case is deliberately exempt from the ratio. A capture that is killed
mid-write leaves a **half-written last line**, and that is the *expected* shape
of a crash rather than evidence that extraction is broken. The reader therefore
classifies an unparseable **final** line as `truncated_tail`, records it, and
excludes it from the abort ratio — everything written before it commits
normally.

The same malformed line anywhere other than the end is `invalid_json` and counts
like any other reject. Position is what distinguishes "the process died" from
"the extractor is emitting garbage", and the two deserve opposite responses:
the first must keep the data, the second must refuse it.

This matters because a crashed run is exactly the data we most want. A stream
that was captured for two hours and then lost the emulator is two hours of
messages that cannot be recovered any other way, and rejecting the file over its
last 40 bytes would throw all of it away.
