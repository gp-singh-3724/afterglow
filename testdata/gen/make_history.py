#!/usr/bin/env python3
"""Assemble the 50-stream Bmiss history corpus.

`testdata/bmiss/runs/` holds the *semantic* fixtures: one stream each, written
to break a specific decision in the parser or the hostile read. This corpus is
the opposite. It holds fifty small streams whose only interesting property is
the *shape of attendance across them*, because on Bmiss that shape is the entire
relationship signal — there is no follow age, no sub tenure and no mod status to
fall back on.

The chat text here is filler and is meant to be. Nothing in this directory is a
fixture for quoting, ranking-by-warmth or the hostile read; it exists so that
"kai has been at 47 of your last 50" can be checked by hand.

Running it must be idempotent: committed output is what the tests read, and no
test ever depends on running this. Re-running it and getting a diff means either
the contract changed or this script did.

Usage:  python3 testdata/gen/make_history.py
"""

import hashlib
import json
import os
from datetime import datetime, timedelta, timezone

US = "\x1f"
OUT = os.path.join(os.path.dirname(__file__), "..", "bmiss", "history")
V = 1
KEY_VERSION = 1
PROFILE = "bmiss-3.4.1-a"
TOOL = "crude-uiautomator"
TOOL_VERSION = "fixture"

ROOM = "room_88214"
HOST = "anaya"

STREAMS = 50
# Weekly, Sundays. Stream 50 lands on 2026-09-06, two days before the corpus was
# written, so "days ago" numbers in the expectations stay small and checkable.
FIRST_STREAM = datetime(2025, 9, 28, 19, 30, 0, tzinfo=timezone.utc)
STREAM_INTERVAL_DAYS = 7

# The gap, in missed sessions, at which a return is worth calling out. Must match
# ReturnGapSessions in internal/recap/signals.go.
RETURN_GAP_SESSIONS = 4


def msg_key(session_id, handle, text, row_kind):
    d = hashlib.sha256(
        (session_id + US + handle + US + text + US + row_kind).encode("utf-8")
    ).digest()
    return d[:8].hex()


def ts(dt):
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


def stream_start(n):
    return FIRST_STREAM + timedelta(days=STREAM_INTERVAL_DAYS * (n - 1))


def session_id(n):
    return f"bmiss:{ROOM}:{stream_start(n).date().isoformat()}"


def run_id(n):
    at = stream_start(n)
    # Deterministic six hex characters, so regeneration is byte-identical.
    suffix = hashlib.sha256(session_id(n).encode("utf-8")).hexdigest()[:6]
    return "r-" + at.strftime("%Y%m%dT%H%M%SZ") + "-" + suffix


def run_start(n):
    return {
        "v": V, "type": "run_start", "run_id": run_id(n), "at": ts(stream_start(n)),
        "session_id": session_id(n), "target_handle": HOST,
        "capture_tool": TOOL, "tool_version": TOOL_VERSION,
        "profile_id": PROFILE, "key_version": KEY_VERSION,
        "device": {"avd": "afterglow-bmiss", "android_api": 36, "model": "Pixel 6",
                   "screen_w": 1080, "screen_h": 2400, "density": 420},
        "device_tz": "Asia/Kolkata",
        "app": {"package": "com.beishijie.bmiss", "version_name": "3.4.1", "version_code": 3410},
        "notes": [],
    }


def pass_start(n, at):
    return {"v": V, "type": "pass_start", "run_id": run_id(n), "at": ts(at),
            "pass_seq": 0, "trigger": "startup_proof", "anchor_ok": True}


def row(n, row_index, handle, text, at, row_kind="message", inline=None):
    sid = session_id(n)
    return {
        "v": V, "type": "row", "run_id": run_id(n), "session_id": sid,
        "pass_seq": 0, "dump_seq": 0, "row_index": row_index,
        "msg_key": msg_key(sid, handle, text, row_kind),
        "key_version": KEY_VERSION,
        "handle": handle, "handle_confidence": "exact",
        "text": text, "text_source": "node_text",
        "inline": inline or [], "badges": [],
        "row_kind": row_kind, "app_ts": None, "captured_at": ts(at),
        "truncated": False,
        "node_path": f"FrameLayout/RecyclerView[id=rv_chat]/LinearLayout[{row_index}]/TextView[0]",
        "profile_id": PROFILE, "locator_level": 1,
    }


def pass_end(n, at, rows):
    keys, seen = [], set()
    for r in rows:
        if r["msg_key"] not in seen:
            seen.add(r["msg_key"])
            keys.append(r["msg_key"])
    texts = sorted(len(r["text"]) for r in rows if r["text"])
    return {
        "v": V, "type": "pass_end", "run_id": run_id(n), "at": ts(at), "pass_seq": 0,
        "stop_reason": "top_reached", "steps": len(rows), "dumps": 1, "rows": len(rows),
        "unique_keys": len(keys),
        "distinct_handles": len({r["handle"] for r in rows if r["handle"]}),
        "reached_room_start": True, "gaps": [],
        "order": keys,
        "quality": {
            "handle_nonempty_pct": round(sum(1 for r in rows if r["handle"]) / max(len(rows), 1), 2),
            "text_nonempty_pct": round(sum(1 for r in rows if r["text"]) / max(len(rows), 1), 2),
            "median_text_len": texts[len(texts) // 2] if texts else 0,
        },
    }


def run_end(n, at, rows):
    return {"v": V, "type": "run_end", "run_id": run_id(n), "at": ts(at),
            "reason": "stream_ended",
            "counts": {"passes": 1, "dumps": 1, "rows": len(rows),
                       "unique_keys": len({r["msg_key"] for r in rows}),
                       "distinct_handles": len({r["handle"] for r in rows if r["handle"]})}}


# --------------------------------------------------------------------------
# Personas. Each one exists to pin one shape of attendance.
# --------------------------------------------------------------------------

KAI_MISSED = {17, 33, 41}          # 47 of 50 — the PROJECT.md streaks example
MIRA_EARLY = set(range(1, 13))     # 1..12
MIRA_RETURN = {45, 46, 47}         # back after 32 missed streams, then settles
GHOST_FROM = 21                    # 21..50 = 30 streams, and opted out
ONCERS_PER_STREAM = 6              # 6 x 50 = oncer_001 .. oncer_300

KAI_TEXT = [
    "evening!! made it on time for once",
    "the lighting looks so much better than last week",
    "same time next week?",
    "told you that route works",
    "ok that was actually clean",
]
MIRA_TEXT = [
    "hiii",
    "you can do it",
    "honestly you sounded happier tonight",
    "ily",
]
STEADY_TEXT = [
    "here",
    "gg",
    "how long have you been at this one",
    "nice",
]
GHOST_TEXT = [
    "hello again",
    "this is the good part",
    "still watching",
]
ONCER_TEXT = [
    "someone linked this in a discord, hi",
    "first time catching you live",
    "what game is this",
    "hi from work lol",
    "the audio is a bit quiet",
    "cool stream",
]


def attendees(n):
    """Who spoke in stream n, as (handle, texts)."""
    out = []
    if n not in KAI_MISSED:
        out.append(("kai", [KAI_TEXT[(n + i) % len(KAI_TEXT)] for i in range(3)]))
    if n in MIRA_EARLY or n in MIRA_RETURN:
        out.append(("mira", [MIRA_TEXT[(n + i) % len(MIRA_TEXT)] for i in range(2)]))
    if n % 5 in (0, 1):
        out.append(("steady", [STEADY_TEXT[(n + i) % len(STEADY_TEXT)] for i in range(2)]))
    if n >= GHOST_FROM:
        out.append(("ghost", [GHOST_TEXT[(n + i) % len(GHOST_TEXT)] for i in range(3)]))
    if n == STREAMS:
        out.append(("newvoice", ["i have watched every one of these and never said anything. thank you"]))
    for i in range(ONCERS_PER_STREAM):
        idx = ONCERS_PER_STREAM * (n - 1) + i + 1
        out.append((f"oncer_{idx:03d}", [ONCER_TEXT[i % len(ONCER_TEXT)]]))
    return out


def build_stream(n):
    start = stream_start(n)
    recs = [run_start(n), pass_start(n, start + timedelta(minutes=3))]
    rows = []
    at = start + timedelta(minutes=3)
    idx = 0

    for handle, texts in attendees(n):
        for text in texts:
            rows.append(row(n, idx, handle, text, at))
            idx += 1
            at += timedelta(seconds=17)

    # dev_null: present every single stream and never quotable. The rows carry
    # an emote and an EMPTY text, which is exactly what an emote-only Bmiss
    # message looks like on the wire, so Message.Quotable() rejects every one of
    # them without any spam heuristic being involved. Note they all collapse to
    # one dedupe key per session, which is the contract's intended behaviour:
    # message counts are distinct-message counts and that under-counts spammers.
    for i in range(6):
        rows.append(row(n, idx, "dev_null", "", at,
                        inline=[{"kind": "emote", "desc": "fire", "at": 0}]))
        idx += 1
        at += timedelta(seconds=3)

    recs += rows
    recs.append(pass_end(n, at + timedelta(minutes=1), rows))
    recs.append(run_end(n, start + timedelta(hours=2), rows))
    return recs


def write_stream(n):
    recs = build_stream(n)
    path = os.path.join(OUT, f"stream-{n:02d}.jsonl")
    with open(path, "w", encoding="utf-8") as f:
        for rec in recs:
            f.write(json.dumps(rec, ensure_ascii=False, separators=(",", ":")) + "\n")
    return sum(1 for r in recs if r["type"] == "row")


# --------------------------------------------------------------------------
# The hand-checkable expectations.
# --------------------------------------------------------------------------

def attendance_ordinals(handle):
    # dev_null is appended by build_stream rather than by attendees(), because
    # its rows are emote-only and take a different shape.
    if handle == "dev_null":
        return list(range(1, STREAMS + 1))
    return [n for n in range(1, STREAMS + 1)
            if any(h == handle for h, _ in attendees(n))]


def expected_for(handle, target):
    """Mirror internal/recap.DeriveSignals, computed independently from the
    persona rules above rather than from the generated files, so that agreeing
    with Go means two derivations agree rather than one being copied."""
    seen = attendance_ordinals(handle)
    prior = [n for n in seen if n < target]
    tonight = target in seen

    first_seen = prior[0] if prior else 0
    last_seen = prior[-1] if prior else 0
    sessions_seen = len(prior) + (1 if tonight else 0)

    combined = prior + ([target] if tonight else [])
    longest_gap = max((b - a - 1 for a, b in zip(combined, combined[1:])), default=0)
    streak = 0
    for i in range(len(combined) - 1, -1, -1):
        if i == len(combined) - 1 or combined[i + 1] - combined[i] == 1:
            streak += 1
        else:
            break

    gap_sessions = target - last_seen - 1 if last_seen else 0
    gap_days = (target - last_seen) * STREAM_INTERVAL_DAYS if last_seen else 0

    if first_seen:
        sessions_since_first = target - first_seen + 1
        tenure_days = (target - first_seen) * STREAM_INTERVAL_DAYS
    else:
        sessions_since_first = 1 if tonight else 0
        tenure_days = 0

    return {
        "sessions_seen": sessions_seen,
        "first_stream": first_seen,
        "last_stream": last_seen,
        "sessions_since_first": sessions_since_first,
        "tenure_days": tenure_days,
        "streak": streak,
        "longest_gap_sessions": longest_gap,
        "gap_sessions": gap_sessions,
        "gap_days": gap_days,
        "returned_after_gap": bool(tonight and last_seen and gap_sessions >= RETURN_GAP_SESSIONS),
        "first_time_speaker": bool(tonight and not prior),
    }


NAMED = ["kai", "mira", "steady", "dev_null", "ghost", "newvoice",
         "oncer_001", "oncer_295", "oncer_300"]


def write_expectations():
    targets = []
    for target in (45, 50):
        targets.append({
            "target_session": target,
            "prior_sessions": target - 1,
            "target_date": stream_start(target).date().isoformat(),
            "handles": {h: expected_for(h, target) for h in NAMED},
        })

    doc = {
        "corpus": {
            "streams": STREAMS,
            "first_stream_date": stream_start(1).date().isoformat(),
            "last_stream_date": stream_start(STREAMS).date().isoformat(),
            "stream_interval_days": STREAM_INTERVAL_DAYS,
            "return_gap_sessions": RETURN_GAP_SESSIONS,
            "opted_out": ["ghost"],
        },
        "field_meanings": {
            "sessions_seen": "captured sessions this handle was present in, counting the target session when they spoke in it",
            "first_stream": "ordinal of their earliest attendance STRICTLY BEFORE the target, 0 if none",
            "last_stream": "ordinal of their latest attendance STRICTLY BEFORE the target, 0 if none — a gap measured from the target itself would always be zero",
            "streak": "consecutive attended sessions ending at their most recent attendance",
            "longest_gap_sessions": "most consecutive sessions ever missed between two attendances",
            "gap_sessions": "consecutive sessions missed immediately before the target",
            "gap_days": "calendar days from last_stream to the target",
            "sessions_since_first": "every captured session from first_stream through the target inclusive — the denominator of the loyalty rate",
            "tenure_days": "calendar days from first_stream to the target",
            "returned_after_gap": "present at the target after missing at least return_gap_sessions",
            "first_time_speaker": "present at the target with no earlier attendance at all",
        },
        "targets": targets,
    }
    with open(os.path.join(OUT, "expected_signals.json"), "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False, indent=2)
        f.write("\n")

    with open(os.path.join(OUT, "optouts.json"), "w", encoding="utf-8") as f:
        json.dump({
            "note": "Author keys that must be excluded before anything is scored, "
                    "counted or badged. ghost has the longest active streak in the "
                    "corpus precisely so that a leak is loud.",
            "author_keys": ["ghost"],
        }, f, ensure_ascii=False, indent=2)
        f.write("\n")


if __name__ == "__main__":
    os.makedirs(OUT, exist_ok=True)
    print("Writing history corpus to testdata/bmiss/history/")
    total = 0
    for n in range(1, STREAMS + 1):
        total += write_stream(n)
    write_expectations()
    print(f"  {STREAMS} streams, {total} rows")
    print("done")
