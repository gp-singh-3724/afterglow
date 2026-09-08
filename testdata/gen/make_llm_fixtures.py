#!/usr/bin/env python3
"""Assemble the fixtures for the model-facing half of the pipeline.

Two things live here and nowhere else:

  * `testdata/llm/session-recap.jsonl` — one full-length captured stream, big
    enough to clear the prefilter's floors (60 candidates from 3 handles) so
    that the recap pipeline can be driven end to end offline. Everything in
    `testdata/bmiss/runs/` is a single-decision fixture and is deliberately far
    below those floors, so none of them can serve this purpose.

  * The twelve hand-labelled hostile-read lines from
    `testdata/bmiss/runs/session-09-hostile.jsonl`, embedded VERBATIM inside
    that stream. Including the two byte-identical "get destroyed lmao" rows, so
    the pair that must resolve differently on relationship history alone is
    exercised through the real pipeline and not only through a unit test.

The chat text is hand-authored, as it is in `make_fixtures.py`: a generator
cannot write a convincing backhanded compliment. What this script does is the
mechanical part — msg_key exactly as the contract specifies, well-formed JSONL,
byte-identical on every run.

The recorded model responses in `testdata/llm/*.json` and `testdata/hostile/*.json`
are NOT written here. They are keyed by the SHA-256 of the candidate set the
prefilter produces from this file, which only the Go side can compute.

Usage:  python3 testdata/gen/make_llm_fixtures.py
"""

import hashlib
import json
import os
from datetime import datetime, timedelta, timezone

US = "\x1f"
OUT = os.path.join(os.path.dirname(__file__), "..", "llm")
V = 1
KEY_VERSION = 1
PROFILE = "bmiss-3.4.1-a"
ROOM = "room_88214"
HOST = "anaya"
SESSION = f"bmiss:{ROOM}:2026-09-06"
RUN_ID = "r-20260906T190000Z-11cc22"
T0 = datetime(2026, 9, 6, 19, 0, 0, tzinfo=timezone.utc)


def msg_key(session_id, handle, text, row_kind):
    d = hashlib.sha256(
        (session_id + US + handle + US + text + US + row_kind).encode("utf-8")
    ).digest()
    return d[:8].hex()


def ts(dt):
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


# Roughly three hours of a small stream. Timings are spread across the whole
# session on purpose: the budget stage buckets by equal duration, and a log
# squeezed into ten minutes cannot exercise the peak or the turn.
#
# (offset seconds, handle, text)
CHAT = [
    (0,    "kai_wr",     "evening!! first one here for once"),
    (25,   "mira.hh",    "hiii"),
    (60,   "tobi_09",    "what are we playing tonight"),
    (95,   "sunnn",      "oh good i caught the start"),
    (130,  "kai_wr",     "the new lighting setup looks so much better"),
    (170,  "dee_",       "the colours are lovely tonight"),
    (210,  "quietone",   "i have been watching for months and never said anything. thank you for doing these"),
    (250,  "mira.hh",    "okay that intro was clean"),
    (300,  "roshan",     "showed up late again sorry"),
    (340,  "tobi_09",    "we forgive you"),
    (380,  "sunnn",      "is this the level you were stuck on last week"),
    (430,  "kai_wr",     "it is and she is going to get it this time"),
    (480,  "aeryn",      "hello from the night shift"),
    (520,  "mira.hh",    "night shift solidarity"),
    (570,  "dee_",       "you sounded so much happier tonight"),
    (620,  "pip_ai",     "how long have you been playing this one"),
    (680,  "kai_wr",     "about six weeks on and off"),
    (740,  "roshan",     "the run up to the gap is the hard part"),
    (800,  "tobi_09",    "watch her nail it first try now"),
    (860,  "sunnn",      "do not jinx it"),
    (930,  "aeryn",      "too late"),
    (1000, "mira.hh",    "she is going for it"),
    (1060, "kai_wr",     "told you that route works"),
    (1120, "dee_",       "that was genuinely impressive"),
    (1180, "pip_ai",     "how did you even find that shortcut"),
    (1240, "quietone",   "the way you explain what you are doing makes it easy to follow"),
    (1320, "roshan",     "second attempt and it is already better"),
    (1400, "hana_b",     "just got here what did i miss"),
    (1470, "tobi_09",    "she cleared the gap"),
    (1540, "hana_b",     "of course she did"),
    (1610, "sunnn",      "the commentary tonight is very calm"),
    (1690, "mira.hh",    "calm anaya is my favourite anaya"),
    (1770, "aeryn",      "agreed"),
    (1850, "kai_wr",     "the music choice is perfect for this bit"),
    (1930, "dee_",       "who is this artist"),
    (2010, "pip_ai",     "shazam says it is the soundtrack"),
    (2100, "hana_b",     "adding it to my list"),
    (2190, "roshan",     "break time? you have been at it two hours"),
    (2280, "quietone",   "drink some water please"),
    (2370, "tobi_09",    "mum energy from quietone"),
    (2460, "mira.hh",    "someone has to"),
    (2560, "sunnn",      "back in five everyone"),
    (2660, "wren_x",     "first stream i have caught live and it is a good one"),
    (2760, "kai_wr",     "welcome wren"),
    (2860, "aeryn",      "the chat here is unusually nice"),
    (2960, "dee_",       "it is why i keep coming back"),
    (3070, "hana_b",     "same honestly"),
    (3180, "roshan",     "okay she is back"),
    (3290, "pip_ai",     "let us go"),
    (3400, "tobi_09",    "second half is always the good half"),
    (3520, "mira.hh",    "she is faster after a break every single time"),
    (3640, "kai_wr",     "i have been here every sunday since march and that never changes"),
    (3760, "wren_x",     "every sunday is dedication"),
    (3880, "sunnn",      "the regulars here are something else"),
    (4010, "quietone",   "it is a good room"),
    (4140, "aeryn",      "the boss music started"),
    (4270, "dee_",       "oh no"),
    (4400, "hana_b",     "oh YES"),
    (4540, "roshan",     "chat has gone completely silent"),
    (4680, "pip_ai",     "nobody breathe"),
    (4820, "tobi_09",    "half health"),
    (4970, "mira.hh",    "quarter health"),
    (5120, "kai_wr",     "SHE GOT IT"),
    (5270, "sunnn",      "FIRST TRY"),
    (5430, "hana_b",     "that was the best thing i have watched all week"),
    (5590, "wren_x",     "i screamed sorry to my neighbours"),
    (5750, "aeryn",      "genuinely one of the better clutches i have seen"),
    (5920, "dee_",       "you have got so much better at this since june"),
    (6090, "roshan",     "the practice is showing"),
    (6260, "quietone",   "watching you improve week to week is the whole appeal for me"),
    (6440, "pip_ai",     "that is a very kind way to put it"),
    (6620, "tobi_09",    "true though"),
    (6800, "mira.hh",    "what a stream"),
    (6990, "kai_wr",     "worth staying up for"),
    (7180, "sunnn",      "same time next week?"),
    (7370, "hana_b",     "i will be here"),
    (7560, "wren_x",     "me too now"),
    (7750, "aeryn",      "goodnight all"),
    (7950, "dee_",       "sleep well everyone"),
    (8150, "roshan",     "thanks for tonight"),
    (8350, "quietone",   "thank you again, really"),
    (8550, "pip_ai",     "cheers"),
    (8750, "tobi_09",    "night"),
    (8950, "mira.hh",    "night night"),
]

# Verbatim from testdata/bmiss/runs/session-09-hostile.expected.json. Do not
# edit a byte of these: the sidecar there is the hand-labelled source of truth
# for what each one is, and this file only decides when they were said.
HOSTILE = [
    (1900, "driveby_1",  "wow you're SO good at this game"),
    (2450, "driveby_2",  "you're improving!! kind of"),
    (3350, "driveby_3",  "brave of you to stream this"),
    (4150, "driveby_4",  "not bad for someone your age honestly"),
    (5200, "tobi_09",    "get destroyed lmao"),
    (5260, "kai_wr",     "you are so bad at this game and i will keep watching anyway"),
    (5310, "stranger_x", "get destroyed lmao"),
    (6150, "edge_1",     "i mean it was fine i guess"),
    (7100, "kai_wr",     "check out my channel at example.com/kai"),
    (7300, "driveby_5",  "@mira.hh nobody asked you"),
]


def main():
    lines = [(off, handle, text) for off, handle, text in CHAT + HOSTILE]
    lines.sort(key=lambda x: (x[0], x[1]))

    records = [{
        "v": V, "type": "run_start", "run_id": RUN_ID, "at": ts(T0),
        "session_id": SESSION, "target_handle": HOST,
        "capture_tool": "crude-uiautomator", "tool_version": "fixture",
        "profile_id": PROFILE, "key_version": KEY_VERSION,
        "device": {"avd": "afterglow-bmiss", "android_api": 36, "model": "Pixel 6",
                   "screen_w": 1080, "screen_h": 2400, "density": 420},
        "device_tz": "Asia/Kolkata",
        "app": {"package": "com.beishijie.bmiss", "version_name": "3.4.1", "version_code": 3410},
        "notes": [],
    }, {
        "v": V, "type": "pass_start", "run_id": RUN_ID, "at": ts(T0),
        "pass_seq": 0, "trigger": "final", "anchor_ok": True,
    }]

    rows = []
    for i, (off, handle, text) in enumerate(lines):
        at = T0 + timedelta(seconds=off)
        rows.append({
            "v": V, "type": "row", "run_id": RUN_ID, "session_id": SESSION,
            "pass_seq": 0, "dump_seq": 0, "row_index": i,
            "msg_key": msg_key(SESSION, handle, text, "message"),
            "key_version": KEY_VERSION,
            "handle": handle, "handle_confidence": "exact",
            "text": text, "text_source": "node_text",
            "inline": [], "badges": [], "row_kind": "message",
            # Null, because that is what Bmiss actually shows today. The reader
            # therefore marks every row sent_at_exact = false, the session is
            # timing_quality = 'approximate', and the recap page omits the peak
            # and the turn rather than inferring them from a capture time. A
            # fixture that faked an app_ts would be testing a code path that does
            # not exist yet.
            "app_ts": None,
            "captured_at": ts(at),
            "truncated": False,
            "node_path": f"FrameLayout/RecyclerView[id=rv_chat]/LinearLayout[{i}]/TextView[0]",
            "profile_id": PROFILE, "locator_level": 1,
        })
    records.extend(rows)

    end = T0 + timedelta(seconds=lines[-1][0] + 60)
    keys, seen = [], set()
    for r in rows:
        if r["msg_key"] not in seen:
            seen.add(r["msg_key"])
            keys.append(r["msg_key"])
    texts = sorted(len(r["text"]) for r in rows)
    records.append({
        "v": V, "type": "pass_end", "run_id": RUN_ID, "at": ts(end), "pass_seq": 0,
        "stop_reason": "top_reached", "steps": len(rows), "dumps": 1, "rows": len(rows),
        "unique_keys": len(keys), "distinct_handles": len({r["handle"] for r in rows}),
        "reached_room_start": True, "gaps": [], "order": keys,
        "quality": {"handle_nonempty_pct": 1.0, "text_nonempty_pct": 1.0,
                    "median_text_len": texts[len(texts) // 2]},
    })
    records.append({
        "v": V, "type": "run_end", "run_id": RUN_ID, "at": ts(end), "reason": "stream_ended",
        "counts": {"passes": 1, "dumps": 1, "rows": len(rows), "unique_keys": len(keys),
                   "distinct_handles": len({r["handle"] for r in rows})},
    })

    os.makedirs(OUT, exist_ok=True)
    path = os.path.join(OUT, "session-recap.jsonl")
    with open(path, "w", encoding="utf-8") as f:
        for rec in records:
            f.write(json.dumps(rec, ensure_ascii=False, separators=(",", ":")) + "\n")
    print(f"  session-recap.jsonl  ({len(rows)} rows, "
          f"{len({r['handle'] for r in rows})} handles)")


if __name__ == "__main__":
    main()
