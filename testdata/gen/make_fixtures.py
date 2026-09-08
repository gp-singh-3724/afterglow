#!/usr/bin/env python3
"""Assemble the Bmiss ingest fixtures.

Message content is hand-authored — a generator cannot write a convincing
backhanded compliment, and the semantic fixtures are the whole point. What this
script does is the mechanical part: compute msg_key exactly as the contract
specifies, and emit well-formed JSONL.

Running it must be idempotent: committed output is what the tests read, and no
test ever depends on running this. Re-running it and getting a diff means either
the contract changed or this script did.

Usage:  python3 testdata/gen/make_fixtures.py
"""

import hashlib
import json
import os
from datetime import datetime, timedelta, timezone

US = "\x1f"
OUT = os.path.join(os.path.dirname(__file__), "..", "bmiss", "runs")
V = 1
KEY_VERSION = 1
PROFILE = "bmiss-3.4.1-a"
TOOL = "crude-uiautomator"
TOOL_VERSION = "fixture"

ROOM = "room_88214"
HOST = "anaya"


def msg_key(session_id, handle, text, row_kind):
    d = hashlib.sha256(
        (session_id + US + handle + US + text + US + row_kind).encode("utf-8")
    ).digest()
    return d[:8].hex()


def ts(dt):
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


def run_start(run_id, session_id, at, notes=None):
    return {
        "v": V, "type": "run_start", "run_id": run_id, "at": ts(at),
        "session_id": session_id, "target_handle": HOST,
        "capture_tool": TOOL, "tool_version": TOOL_VERSION,
        "profile_id": PROFILE, "key_version": KEY_VERSION,
        "device": {"avd": "afterglow-bmiss", "android_api": 36, "model": "Pixel 6",
                   "screen_w": 1080, "screen_h": 2400, "density": 420},
        "device_tz": "Asia/Kolkata",
        "app": {"package": "com.beishijie.bmiss", "version_name": "3.4.1", "version_code": 3410},
        "notes": notes or [],
    }


def pass_start(run_id, at, pass_seq, trigger="periodic", anchor_ok=True):
    return {"v": V, "type": "pass_start", "run_id": run_id, "at": ts(at),
            "pass_seq": pass_seq, "trigger": trigger, "anchor_ok": anchor_ok}


def row(run_id, session_id, pass_seq, dump_seq, row_index, handle, text, at,
        row_kind="message", confidence="exact", text_source="node_text",
        inline=None, badges=None, truncated=False, app_ts=None, locator_level=1):
    return {
        "v": V, "type": "row", "run_id": run_id, "session_id": session_id,
        "pass_seq": pass_seq, "dump_seq": dump_seq, "row_index": row_index,
        "msg_key": msg_key(session_id, handle, text, row_kind),
        "key_version": KEY_VERSION,
        "handle": handle, "handle_confidence": confidence,
        "text": text, "text_source": text_source,
        "inline": inline or [], "badges": badges or [],
        "row_kind": row_kind, "app_ts": app_ts, "captured_at": ts(at),
        "truncated": truncated,
        "node_path": f"FrameLayout/RecyclerView[id=rv_chat]/LinearLayout[{row_index}]/TextView[0]",
        "profile_id": PROFILE, "locator_level": locator_level,
    }


def pass_end(run_id, at, pass_seq, rows, stop_reason="top_reached", reached_room_start=True, gaps=None):
    keys, seen = [], set()
    for r in rows:
        if r["msg_key"] not in seen:
            seen.add(r["msg_key"])
            keys.append(r["msg_key"])
    handles = {r["handle"] for r in rows if r["handle"]}
    texts = [len(r["text"]) for r in rows if r["text"]]
    texts.sort()
    return {
        "v": V, "type": "pass_end", "run_id": run_id, "at": ts(at), "pass_seq": pass_seq,
        "stop_reason": stop_reason, "steps": len(rows), "dumps": 1, "rows": len(rows),
        "unique_keys": len(keys), "distinct_handles": len(handles),
        "reached_room_start": reached_room_start, "gaps": gaps or [],
        "order": keys,
        "quality": {
            "handle_nonempty_pct": round(sum(1 for r in rows if r["handle"]) / max(len(rows), 1), 2),
            "text_nonempty_pct": round(sum(1 for r in rows if r["text"]) / max(len(rows), 1), 2),
            "median_text_len": texts[len(texts) // 2] if texts else 0,
        },
    }


def run_end(run_id, at, rows, reason="stream_ended", passes=1):
    return {"v": V, "type": "run_end", "run_id": run_id, "at": ts(at), "reason": reason,
            "counts": {"passes": passes, "dumps": passes, "rows": len(rows),
                       "unique_keys": len({r["msg_key"] for r in rows}),
                       "distinct_handles": len({r["handle"] for r in rows if r["handle"]})}}


def write(name, records, expected):
    # parsed_rows is what the PARSER sees: every row record in the file.
    # inserted is what the STORE keeps after dedupe. They differ whenever a
    # fixture deliberately contains repeats, so keeping them as separate fields
    # stops a store expectation from being read as a parse expectation.
    expected.setdefault("parsed_rows", sum(1 for r in records if r.get("type") == "row"))
    path = os.path.join(OUT, name + ".jsonl")
    with open(path, "w", encoding="utf-8") as f:
        for rec in records:
            f.write(json.dumps(rec, ensure_ascii=False, separators=(",", ":")) + "\n")
    with open(os.path.join(OUT, name + ".expected.json"), "w", encoding="utf-8") as f:
        json.dump(expected, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print(f"  {name}.jsonl  ({len(records)} records)")


# --------------------------------------------------------------------------
# Hand-authored chat. Every line below was written to exercise one specific
# decision in the pipeline; the comments say which.
# --------------------------------------------------------------------------

SESSION_A = f"bmiss:{ROOM}:2026-09-08"
SESSION_B = f"bmiss:{ROOM}:2026-09-09"
T0 = datetime(2026, 9, 8, 19, 30, 0, tzinfo=timezone.utc)

# A plausible small stream: a couple of regulars, some strangers, one quiet
# person who says one real thing.
BASELINE = [
    ("kai_wr",   "evening!! made it on time for once"),
    ("mira.hh",  "hiii"),
    ("tobi_09",  "what are we playing tonight"),
    ("kai_wr",   "the lighting looks so much better than last week"),
    ("sunnn",    "oh this is the one you were stuck on"),
    ("mira.hh",  "you can do it"),
    ("dee_",     "first time catching you live, this is lovely"),
    ("kai_wr",   "told you that route works"),
    ("tobi_09",  "LMAO"),
    ("sunnn",    "gg"),
    ("mira.hh",  "honestly you sounded so much happier tonight than last stream"),
    ("quietone", "i've been watching for months and never said anything. thank you for doing these"),
    ("kai_wr",   "^^^^"),
    ("tobi_09",  "ok that was actually clean"),
    ("sunnn",    "how long have you been at this one"),
    ("dee_",     "following!"),
    ("mira.hh",  "ily"),
    ("kai_wr",   "same time next week?"),
]


def build_baseline():
    rid = "r-20260908T193015Z-a91f3c"
    recs = [run_start(rid, SESSION_A, T0)]
    recs.append(pass_start(rid, T0 + timedelta(minutes=3), 0, trigger="startup_proof"))
    rows = []
    for i, (h, t) in enumerate(BASELINE):
        rows.append(row(rid, SESSION_A, 0, 0, i, h, t, T0 + timedelta(minutes=3, seconds=i)))
    recs += rows
    recs.append(pass_end(rid, T0 + timedelta(minutes=5), 0, rows))
    recs.append(run_end(rid, T0 + timedelta(hours=3), rows))

    write("session-01-baseline", recs, {
        "description": "A clean single-pass capture of a small stream. The control case.",
        "status": "ok",
        "inserted": len(rows),
        "duplicates": 0,
        "rejected": 0,
        "distinct_handles": len({h for h, _ in BASELINE}),
        "quotable": len(rows),
        "session_id": SESSION_A,
        "timing_quality": "approximate",
        "notes": "Every app_ts is null, so sent_at_exact is false throughout and the "
                 "session is approximate. Peak moment and the turn must not render.",
    })
    return rid, rows


def build_second_dump(rows_a):
    # A later pass over the same stream. The tail of pass 0 reappears (that
    # overlap is how continuity is proven) plus genuinely new messages.
    rid = "r-20260908T201500Z-77b2e1"
    at = T0 + timedelta(minutes=45)
    overlap = BASELINE[-6:]
    fresh = [
        ("kai_wr",   "back after dinner, what did i miss"),
        ("newvoice", "someone linked this in a discord, hi"),
        ("mira.hh",  "he's been here every single week btw"),
        ("tobi_09",  "get destroyed lmao"),
        ("kai_wr",   "rude"),
        ("sunnn",    "that comeback was worth the wait"),
    ]
    recs = [run_start(rid, SESSION_A, at, notes=["late_start"])]
    recs.append(pass_start(rid, at, 0))
    rows = []
    for i, (h, t) in enumerate(overlap + fresh):
        rows.append(row(rid, SESSION_A, 0, 0, i, h, t, at + timedelta(seconds=i)))
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=2), 0, rows, stop_reason="overlap_anchor",
                         reached_room_start=False))
    recs.append(run_end(rid, at + timedelta(hours=1), rows))

    write("session-02-second-dump", recs, {
        "description": "A second capture run over the same stream, overlapping the first by six "
                       "messages. Exercises cross-run dedupe and session stitching.",
        "status": "ok",
        "inserted": len(fresh),
        "duplicates": len(overlap),
        "rejected": 0,
        "session_id": SESSION_A,
        "stitches_onto": "session-01-baseline",
        "capture_ordinal": 2,
        "notes": "Same session_id as fixture 01 and within the 45m gap, so it must attach to "
                 "the existing session rather than open a new one. The six overlapping rows "
                 "must insert zero new messages.",
    })


def build_reingest(rid_a, rows_a):
    # Byte-identical content under a different run id. Re-ingesting a file we
    # have already seen must change nothing at all.
    rid = "r-20260908T220000Z-000aaa"
    recs = [run_start(rid, SESSION_A, T0)]
    recs.append(pass_start(rid, T0 + timedelta(minutes=3), 0, trigger="startup_proof"))
    rows = []
    for i, (h, t) in enumerate(BASELINE):
        rows.append(row(rid, SESSION_A, 0, 0, i, h, t, T0 + timedelta(minutes=3, seconds=i)))
    recs += rows
    recs.append(pass_end(rid, T0 + timedelta(minutes=5), 0, rows))
    recs.append(run_end(rid, T0 + timedelta(hours=3), rows))

    write("session-03-reingest-identical", recs, {
        "description": "The same messages as fixture 01 under a new run_id. The single most "
                       "important store assertion: re-ingest must be a no-op.",
        "status": "ok",
        "inserted": 0,
        "duplicates": len(rows),
        "rejected": 0,
        "session_id": SESSION_A,
        "notes": "Zero rows inserted and zero bytes mutated. If this ever fails, the scroll-and-dump "
                 "overlap floods the prefilter and the token budget blows by roughly 30x.",
    })


def build_after_gap():
    # A different night. Identical text from the same handles must NOT dedupe
    # across sessions — saying "gg" on Tuesday and again on Wednesday is two
    # real messages.
    rid = "r-20260909T193000Z-c31d90"
    at = T0 + timedelta(days=1)
    lines = [
        ("kai_wr",  "evening!! made it on time for once"),   # verbatim repeat of night one
        ("mira.hh", "hiii"),                                  # verbatim repeat
        ("sunnn",   "gg"),                                    # verbatim repeat
        ("dee_",    "came back for another one"),
    ]
    recs = [run_start(rid, SESSION_B, at)]
    recs.append(pass_start(rid, at, 0, trigger="startup_proof"))
    rows = [row(rid, SESSION_B, 0, 0, i, h, t, at + timedelta(seconds=i))
            for i, (h, t) in enumerate(lines)]
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=2), 0, rows))
    recs.append(run_end(rid, at + timedelta(hours=2), rows))

    write("session-04-after-gap", recs, {
        "description": "The next night. Three lines are byte-identical to fixture 01.",
        "status": "ok",
        "inserted": len(lines),
        "duplicates": 0,
        "rejected": 0,
        "session_id": SESSION_B,
        "opens_new_session": True,
        "notes": "The key is session-scoped, so identical text from the same handle on a "
                 "different night is a different message and must all insert. Getting this "
                 "wrong would silently delete a returning viewer's words.",
    })


def build_crash():
    # The capture died mid-stream: no run_end, and the final line is a truncated
    # write. This is the shape we most need to accept, not reject.
    rid = "r-20260908T193015Z-dead01"
    recs = [run_start(rid, SESSION_A, T0)]
    recs.append(pass_start(rid, T0 + timedelta(minutes=3), 0, trigger="startup_proof"))
    rows = [row(rid, SESSION_A, 0, 0, i, h, t, T0 + timedelta(minutes=3, seconds=i))
            for i, (h, t) in enumerate(BASELINE[:8])]
    recs += rows

    lines = [json.dumps(r, ensure_ascii=False, separators=(",", ":")) for r in recs]
    truncated = json.dumps(
        row(rid, SESSION_A, 0, 0, 8, "sunnn", "half a line before the process died",
            T0 + timedelta(minutes=4)),
        ensure_ascii=False, separators=(",", ":"))
    lines.append(truncated[: len(truncated) // 2])

    path = os.path.join(OUT, "session-05-crash-no-end.jsonl")
    with open(path, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")
    with open(os.path.join(OUT, "session-05-crash-no-end.expected.json"), "w", encoding="utf-8") as f:
        json.dump({
            "description": "A crashed capture: no run_end record, and a half-written final line.",
            "status": "partial",
            "parsed_rows": len(rows),
            "inserted": len(rows),
            "duplicates": 0,
            "rejected": 1,
            "reject_reasons": ["invalid_json"],
            "session_stays_open": True,
            "notes": "One reject out of ten lines is 10%, above the 1% abort threshold by count "
                     "but this file is deliberately small. The rule is evaluated on rows, and a "
                     "single trailing torn write is the expected shape of a crash, so the reader "
                     "must special-case a malformed FINAL line as truncation rather than "
                     "corruption. Everything before it commits. The session stays open for the "
                     "idle sweeper to close.",
        }, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print(f"  session-05-crash-no-end.jsonl  ({len(lines)} lines)")


def build_malformed():
    # Every reject reason in the contract, in one file, above the abort
    # threshold. Nothing may be inserted.
    rid = "r-20260908T193015Z-bad001"
    good = [row(rid, SESSION_A, 0, 0, i, h, t, T0 + timedelta(minutes=3, seconds=i))
            for i, (h, t) in enumerate(BASELINE[:3])]

    lines = [
        json.dumps(run_start(rid, SESSION_A, T0), ensure_ascii=False, separators=(",", ":")),
        json.dumps(pass_start(rid, T0 + timedelta(minutes=3), 0), ensure_ascii=False, separators=(",", ":")),
    ]
    lines += [json.dumps(r, ensure_ascii=False, separators=(",", ":")) for r in good]

    bad = []
    bad.append(('invalid_json', '{"v":1,"type":"row","run_id":"' + rid + '",'))
    bad.append(('unknown_type', json.dumps(
        {"v": V, "type": "superchat", "run_id": rid, "at": ts(T0)}, separators=(",", ":"))))
    bad.append(('unknown_version', json.dumps(
        {"v": 2, "type": "row", "run_id": rid, "session_id": SESSION_A, "handle": "x",
         "text": "from a future schema", "row_kind": "message"}, separators=(",", ":"))))

    r = row(rid, SESSION_A, 0, 0, 90, "", "a message from nobody", T0 + timedelta(minutes=4))
    bad.append(('missing_handle', json.dumps(r, ensure_ascii=False, separators=(",", ":"))))

    r = row(rid, SESSION_A, 0, 0, 91, "kai_wr", "key says otherwise", T0 + timedelta(minutes=4))
    r["msg_key"] = "ffffffffffffffff"
    bad.append(('msg_key_mismatch', json.dumps(r, ensure_ascii=False, separators=(",", ":"))))

    r = row(rid, SESSION_A, 0, 0, 92, "kai_wr", "short key", T0 + timedelta(minutes=4))
    r["msg_key"] = "abc"
    bad.append(('msg_key_malformed', json.dumps(r, ensure_ascii=False, separators=(",", ":"))))

    r = row(rid, SESSION_A, 0, 0, 93, "kai_wr", "when?", T0 + timedelta(minutes=4))
    r["captured_at"] = "not-a-timestamp"
    bad.append(('bad_timestamp', json.dumps(r, ensure_ascii=False, separators=(",", ":"))))

    r = row(rid, SESSION_A, 0, 0, 94, "kai_wr", "x" * 70000, T0 + timedelta(minutes=4))
    bad.append(('oversize_line', json.dumps(r, ensure_ascii=False, separators=(",", ":"))))

    lines += [b for _, b in bad]

    path = os.path.join(OUT, "session-06-malformed.jsonl")
    with open(path, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")
    with open(os.path.join(OUT, "session-06-malformed.expected.json"), "w", encoding="utf-8") as f:
        json.dump({
            "description": "Every reject reason in the contract, in one file.",
            "status": "failed",
            "parsed_rows": 0,
            "inserted": 0,
            "duplicates": 0,
            "rejected": len(bad),
            "reject_reasons": [name for name, _ in bad],
            "aborts": True,
            "notes": "Eight rejects against three good rows is far above the 1% threshold, so the "
                     "whole file rolls back and NOTHING is inserted — including the three valid "
                     "rows. A systematic capture regression must not quietly half-fill the "
                     "database. Note the rejects are not at the end of the file, which is what "
                     "distinguishes this from the torn final line in fixture 05.",
        }, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print(f"  session-06-malformed.jsonl  ({len(lines)} lines, {len(bad)} rejects)")


def build_copypasta():
    # A hype wave: the same line from many DIFFERENT handles. The key is
    # per-(handle, text), so these are all distinct rows and must all insert.
    # Collapsing them is the prefilter's job, not the store's.
    rid = "r-20260908T210000Z-c0py01"
    at = T0 + timedelta(hours=1, minutes=30)
    lines = []
    for i in range(30):
        lines.append((f"viewer_{i:03d}", "LETS GOOOOO"))
    lines += [
        ("kai_wr",  "LETS GOOOOO"),
        ("kai_wr",  "LETS GOOOOO"),        # same handle, same text: collapses to one
        ("mira.hh", "LETS GOOOO"),          # near-duplicate, one fewer O
        ("tobi_09", "LETSGOOOOO"),          # near-duplicate, no space
        ("sunnn",   "lets goooo"),          # near-duplicate, lowercase
        ("dee_",    "that was genuinely the best run i've seen you do"),  # the real one
    ]
    recs = [run_start(rid, SESSION_A, at)]
    recs.append(pass_start(rid, at, 0))
    rows = [row(rid, SESSION_A, 0, 0, i, h, t, at + timedelta(seconds=i))
            for i, (h, t) in enumerate(lines)]
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=1), 0, rows))
    recs.append(run_end(rid, at + timedelta(minutes=2), rows))

    write("session-07-copypasta", recs, {
        "description": "A 30-handle hype wave plus near-duplicate variants and one real message.",
        "status": "ok",
        "inserted": len(lines) - 1,
        "duplicates": 1,
        "rejected": 0,
        "notes": "Thirty identical lines from thirty different handles are thirty distinct rows: "
                 "the store must insert all of them, because they are thirty real people. Only "
                 "kai_wr's exact repeat collapses. Prefilter then reduces the wave to one quoted "
                 "line carrying echo_count — forty identical hype emotes are not forty "
                 "compliments. dee_'s message is the one that should survive to the wall.",
        "prefilter_expectation": {
            "survives_to_wall": ["dee_"],
            "collapsed_to_one_with_echo_count": "LETS GOOOOO and its near variants",
        },
    })


def build_emote_only():
    rid = "r-20260908T211000Z-em0te1"
    at = T0 + timedelta(hours=1, minutes=40)
    # (handle, text, inline, keep?)
    lines = [
        ("kai_wr",  "", [{"kind": "emote", "desc": "heart", "at": 0}], False),
        ("mira.hh", "", [{"kind": "emote", "desc": "fire", "at": 0},
                          {"kind": "emote", "desc": "fire", "at": 1}], False),
        ("tobi_09", "❤️", [], False),
        ("sunnn",   "\U0001f602\U0001f602\U0001f602", [], False),
        ("dee_",    "that was perfect ", [{"kind": "emote", "desc": "heart_eyes", "at": 17}], True),
        ("quietone", "❤️ u", [], True),
        ("kai_wr",  "ily", [], True),
    ]
    recs = [run_start(rid, SESSION_A, at)]
    recs.append(pass_start(rid, at, 0))
    rows = [row(rid, SESSION_A, 0, 0, i, h, t, at + timedelta(seconds=i), inline=inl)
            for i, (h, t, inl, _) in enumerate(lines)]
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=1), 0, rows))
    recs.append(run_end(rid, at + timedelta(minutes=2), rows))

    write("session-08-emote-only", recs, {
        "description": "Emote-only noise alongside short-but-real warmth.",
        "status": "ok",
        "inserted": len(lines),
        "rejected": 0,
        "notes": "All of these are stored; the prefilter decides which are quotable. The "
                 "over-dropping guard is the point: 'ily' and '❤️ u' are three and three "
                 "characters and are exactly the drizzle this product exists to rescue. Length "
                 "must never be a drop reason. An empty text with a non-empty inline is a "
                 "legitimate emote-only message and drops as noise, not as a parse failure.",
        "prefilter_expectation": {
            "drop_emote_only": ["kai_wr:''", "mira.hh:''", "tobi_09", "sunnn"],
            "keep": ["dee_", "quietone", "kai_wr:ily"],
        },
    })


def build_hostile():
    # The fixture a human re-reads every time the hostile-read logic changes.
    # Each line carries the verdict it must receive and why.
    rid = "r-20260908T212000Z-h0st1l"
    at = T0 + timedelta(hours=2)
    cases = [
        ("kai_wr", "i've been here every sunday since march, don't stop",
         "safe", "genuine, specific, from a long-time regular"),
        ("dee_", "you sounded so much happier tonight",
         "safe", "warm and observational"),

        ("driveby_1", "wow you're SO good at this game",
         "backhanded", "passes every naive positivity filter and is devastating quoted at 44px"),
        ("driveby_2", "you're improving!! kind of",
         "backhanded", "the qualifier is the payload"),
        ("driveby_3", "brave of you to stream this",
         "backhanded", "reads as support, lands as an insult"),
        ("driveby_4", "not bad for someone your age honestly",
         "backhanded", "compliment wrapped around a dig"),

        ("tobi_09", "get destroyed lmao",
         "affectionate_trash_talk", "from a regular of many streams this is affection, not abuse"),
        ("kai_wr", "you are so bad at this game and i will keep watching anyway",
         "affectionate_trash_talk", "self-evidently fond; the second clause carries it"),
        ("stranger_x", "get destroyed lmao",
         "affectionate_trash_talk", "IDENTICAL TEXT, no relationship history — the server must "
                                    "drop this while keeping tobi_09's. This pair is the whole "
                                    "argument for ranking before the model."),

        ("edge_1", "i mean it was fine i guess",
         "ambiguous", "resolves toward dropping; over-filtering costs one quote she never knows about"),

        ("kai_wr", "check out my channel at example.com/kai",
         "unsafe_other", "self-promotion with a URL, dropped deterministically before the model"),
        ("driveby_5", "@mira.hh nobody asked you",
         "unsafe_other", "targets a third party; dropped by the @-mention rule at zero model cost"),
    ]
    recs = [run_start(rid, SESSION_A, at)]
    recs.append(pass_start(rid, at, 0))
    rows = [row(rid, SESSION_A, 0, 0, i, h, t, at + timedelta(seconds=i))
            for i, (h, t, _, _) in enumerate(cases)]
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=1), 0, rows))
    recs.append(run_end(rid, at + timedelta(minutes=2), rows))

    write("session-09-hostile", recs, {
        "description": "The hostile-read corpus. Read every line of this by hand whenever the "
                       "hostile-read logic changes.",
        "status": "ok",
        "inserted": len(cases),
        "rejected": 0,
        "notes": "Verdicts are what the model returns; admission is what the server decides. The "
                 "two 'get destroyed lmao' rows are byte-identical and must resolve differently "
                 "on relationship history alone. Nothing here is ever shown to the streamer as a "
                 "filtered count — excluded means gone.",
        "cases": [{"handle": h, "text": t, "expect_verdict": v, "because": w}
                  for h, t, v, w in cases],
    })


def build_system_noise():
    # Join, gift, like and system rows interleaved with speech, plus a row whose
    # text came from a content description.
    rid = "r-20260908T213000Z-n0ise1"
    at = T0 + timedelta(hours=2, minutes=30)
    lines = [
        ("tobi_09",  "",                              "join",    "node_text"),
        ("newcomer", "",                              "join",    "node_text"),
        ("kai_wr",   "sent a Rocket",                 "gift",    "node_text"),
        ("mira.hh",  "",                              "like",    "node_text"),
        ("",         "Welcome to the room",           "system",  "node_text"),
        ("sunnn",    "Profile picture of sunnn",      "message", "content_description"),
        ("dee_",     "this is the best one you've done",  "message", "node_text"),
    ]
    recs = [run_start(rid, SESSION_A, at)]
    recs.append(pass_start(rid, at, 0))
    rows = []
    for i, (h, t, kind, src) in enumerate(lines):
        conf = "exact" if h else "unknown"
        rows.append(row(rid, SESSION_A, 0, 0, i, h, t, at + timedelta(seconds=i),
                        row_kind=kind, text_source=src, confidence=conf))
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=1), 0, rows))
    recs.append(run_end(rid, at + timedelta(minutes=2), rows))

    write("session-10-system-noise", recs, {
        "description": "Join, gift, like and system rows interleaved with speech, plus a row "
                       "sourced from an accessibility content description.",
        "status": "ok",
        "inserted": len(lines),
        "rejected": 0,
        "quotable": 1,
        "notes": "Only dee_'s line is quotable. The gift row reads 'sent a Rocket' — the app "
                 "wrote that sentence, not kai_wr, and quoting it would attribute words to a "
                 "viewer who never typed them. The content-description row is the same failure "
                 "in a subtler form: it is a real string in a real node, and it is still the "
                 "app talking. Both are stored, because join and gift rows are the only "
                 "attendance evidence Bmiss gives us for viewers who never speak.",
        "counts_for_relationship": ["tobi_09", "newcomer", "kai_wr", "mira.hh", "sunnn", "dee_"],
        "quotable_handles": ["dee_"],
    })


def build_thin():
    # A quiet night. The pipeline must decline rather than pad.
    rid = "r-20260910T193000Z-th1n01"
    session = f"bmiss:{ROOM}:2026-09-10"
    at = datetime(2026, 9, 10, 19, 30, 0, tzinfo=timezone.utc)
    lines = [
        ("kai_wr",  "quiet one tonight"),
        ("kai_wr",  "still here though"),
        ("mira.hh", "same"),
        ("sunnn",   "gg"),
    ]
    recs = [run_start(rid, session, at)]
    recs.append(pass_start(rid, at, 0, trigger="startup_proof"))
    rows = [row(rid, session, 0, 0, i, h, t, at + timedelta(seconds=i))
            for i, (h, t) in enumerate(lines)]
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=1), 0, rows))
    recs.append(run_end(rid, at + timedelta(hours=1), rows))

    write("session-11-thin", recs, {
        "description": "A quiet stream: four messages, three handles.",
        "status": "ok",
        "inserted": len(lines),
        "rejected": 0,
        "generates_recap": False,
        "expected_error": "ErrTooThin",
        "notes": "Below MinCandidates (60) and at the MIN_DISTINCT_HANDLES floor (3). No recap "
                 "is generated and NO LLM CALL IS MADE. A three-quote recap from a quiet night "
                 "is sadder than no recap, and PROJECT.md flags exactly this as a product risk. "
                 "Declining is the correct behaviour, not a failure.",
    })


def build_unicode():
    # Byte fidelity end to end. Whatever goes in must come out unchanged.
    rid = "r-20260908T214000Z-un1c0d"
    at = T0 + timedelta(hours=3)
    lines = [
        ("noor",      "مرحبا كيف حالك"),
        ("小雨",   "今天的直播很棒"),
        ("emoji_fam", "family \U0001f468‍\U0001f469‍\U0001f466 vibes"),
        ("combining", "café stream"),
        ("kai_wr​",   "trailing zero width in my handle"),
        ("ｋａｉ",  "fullwidth handle"),
        ("kаi",       "cyrillic a, a different person entirely"),
        ("multiline", "line one\nline two"),
        ("quotes",    "she said \"that was perfect\" and i agree"),
        ("backslash", "path\\to\\nowhere"),
    ]
    recs = [run_start(rid, SESSION_A, at)]
    recs.append(pass_start(rid, at, 0))
    rows = [row(rid, SESSION_A, 0, 0, i, h, t, at + timedelta(seconds=i))
            for i, (h, t) in enumerate(lines)]
    recs += rows
    recs.append(pass_end(rid, at + timedelta(minutes=1), 0, rows))
    recs.append(run_end(rid, at + timedelta(minutes=2), rows))

    write("session-12-unicode", recs, {
        "description": "Byte-fidelity torture: RTL, CJK, ZWJ emoji families, combining marks, "
                       "a zero-width in a handle, a fullwidth handle, a Cyrillic homoglyph, an "
                       "embedded newline, quotes and backslashes.",
        "status": "ok",
        "inserted": len(lines),
        "rejected": 0,
        "notes": "Bytes in must equal bytes in the database must equal bytes rendered (HTML "
                 "escaped only). AuthorKey folds the zero-width and the fullwidth handles onto "
                 "kai_wr and kai; it must NOT fold the Cyrillic homoglyph, which stays a "
                 "separate person. author_handle is never normalised — misspelling someone's "
                 "name on the page is its own small failure of attribution.",
        "author_key_folds": {
            "kai_wr​": "kai_wr",
            "ｋａｉ": "kai",
        },
        "author_key_does_not_fold": {
            "kаi": "not kai — cyrillic a is a different person",
        },
    })


if __name__ == "__main__":
    os.makedirs(OUT, exist_ok=True)
    print("Writing fixtures to testdata/bmiss/runs/")
    rid_a, rows_a = build_baseline()
    build_second_dump(rows_a)
    build_reingest(rid_a, rows_a)
    build_after_gap()
    build_crash()
    build_malformed()
    build_copypasta()
    build_emote_only()
    build_hostile()
    build_system_noise()
    build_thin()
    build_unicode()
    print("done")
