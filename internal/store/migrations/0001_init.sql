-- Afterglow initial schema.
--
-- Up-only. There are no down migrations: at this scale they are written once,
-- never tested, and never run, and the real recovery path is restore-from-backup
-- or a new forward migration. Untested rollback SQL is ceremony that looks like
-- safety.
--
-- Two rules from CLAUDE.md shape almost every table below:
--   * Attribution is sacred. If provenance cannot be proven, it does not render.
--   * Short retention on raw chat.
-- Those two pull in opposite directions, and the places where they are
-- reconciled are commented where they occur.

-- ---------------------------------------------------------------------------
-- channels
-- ---------------------------------------------------------------------------
CREATE TABLE channels (
    id                      BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    platform                TEXT NOT NULL
                            CHECK (platform IN ('bmiss','twitch','youtube')),
    platform_channel_id     TEXT NOT NULL,
    display_name            TEXT NOT NULL,
    slug                    TEXT NOT NULL,

    -- The recap URL carries a date, and it has to read as *her* date. A UTC
    -- date on a 2am stream is the wrong day and she will notice.
    timezone                TEXT NOT NULL DEFAULT 'UTC',

    watched                 BOOLEAN NOT NULL DEFAULT TRUE,

    -- Per-channel, not a constant: Bmiss (hours between scroll-dumps of one
    -- stream) and Twitch (a five-minute reconnect) genuinely differ. This is a
    -- real difference, not speculative configurability.
    session_gap             INTERVAL NOT NULL DEFAULT '45 minutes',

    retention_days          INTEGER NOT NULL DEFAULT 7
                            CHECK (retention_days BETWEEN 1 AND 90),

    -- Presence rows outlive raw chat. See author_sessions for why, and for the
    -- privacy limit that this column enforces.
    presence_retention_days INTEGER NOT NULL DEFAULT 365
                            CHECK (presence_retention_days BETWEEN 1 AND 3650),

    -- Per-channel calibration: what warmth looks like in this room differs
    -- wildly between a chess channel and a Rust channel.
    prefilter_config        JSONB NOT NULL DEFAULT '{}'::jsonb,

    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),

    UNIQUE (platform, platform_channel_id),
    UNIQUE (platform, slug)
);

COMMENT ON TABLE channels IS
    'One watched channel. The MAX_WATCHED_CHANNELS cap is enforced in Go under an '
    'advisory lock rather than by a trigger: two enforcement mechanisms drift, and '
    'CLAUDE.md says the cap lives in code.';

-- ---------------------------------------------------------------------------
-- sessions
-- ---------------------------------------------------------------------------
CREATE TABLE sessions (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id        BIGINT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,

    -- The platform's own stream id when it has one (Twitch). NULL on Bmiss,
    -- where session identity is stitched from timing instead.
    source_session_id TEXT,

    started_at        TIMESTAMPTZ NOT NULL,
    last_event_at     TIMESTAMPTZ NOT NULL,
    ended_at          TIMESTAMPTZ,
    local_date        DATE NOT NULL,

    state             TEXT NOT NULL DEFAULT 'open'
                      CHECK (state IN ('open','closed','recapped','abandoned')),

    -- 'approximate' when any message in the session lacks a real send time,
    -- which on Bmiss is the common case. This is the flag the recap page reads
    -- to decide whether "peak moment" and "the turn" may render at all: those
    -- sections need real per-message timing, and inferring them from capture
    -- time would be presenting a guess as an observation.
    timing_quality    TEXT NOT NULL DEFAULT 'exact'
                      CHECK (timing_quality IN ('exact','approximate')),

    capture_runs      INTEGER NOT NULL DEFAULT 0,
    message_count     INTEGER NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- NULLs never conflict in Postgres, so this constrains Twitch without
    -- affecting Bmiss.
    UNIQUE (channel_id, source_session_id)
);

CREATE INDEX sessions_open_idx
    ON sessions (channel_id, last_event_at DESC) WHERE state = 'open';
CREATE INDEX sessions_recap_due_idx
    ON sessions (last_event_at) WHERE state = 'closed';

-- ---------------------------------------------------------------------------
-- messages
-- ---------------------------------------------------------------------------
CREATE TABLE messages (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id       BIGINT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    session_id       BIGINT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,

    source_id        TEXT,
    dedupe_key       BYTEA NOT NULL,

    -- Byte-exact, exactly as displayed. The page must spell people's names the
    -- way they spell them; misspelling a handle is its own small failure of
    -- attribution.
    author_handle    TEXT NOT NULL,
    -- Normalised. Every join, opt-out check and relationship statistic uses
    -- this and never author_handle. The two must never be swapped.
    author_key       TEXT NOT NULL,
    author_source_id TEXT,

    -- Byte-for-byte what the viewer typed. Never UPDATEd, by anything, ever.
    text             TEXT NOT NULL,
    -- Emotes and inline images live beside the text rather than inside it, so
    -- that text stays a string a viewer actually typed.
    inline           JSONB NOT NULL DEFAULT '[]'::jsonb,
    badges           JSONB NOT NULL DEFAULT '[]'::jsonb,

    kind             TEXT NOT NULL DEFAULT 'chat'
                     CHECK (kind IN ('chat','gift','join','like','system')),
    -- A content description is authored by the app, not the viewer, so a row
    -- sourced from one is permanently non-quotable.
    text_source      TEXT NOT NULL DEFAULT 'node_text'
                     CHECK (text_source IN ('node_text','content_description','api')),
    handle_confidence TEXT NOT NULL DEFAULT 'exact'
                     CHECK (handle_confidence IN ('exact','split','unknown')),
    truncated        BOOLEAN NOT NULL DEFAULT FALSE,

    sent_at          TIMESTAMPTZ NOT NULL,
    sent_at_exact    BOOLEAN NOT NULL,
    captured_at      TIMESTAMPTZ NOT NULL,
    capture_ordinal  INTEGER NOT NULL DEFAULT 1,
    seq              INTEGER NOT NULL,

    extra            JSONB NOT NULL DEFAULT '{}'::jsonb,

    -- Retention is measured from capture, not from sent_at: "how long we keep
    -- it" is a fact about us, not about the message.
    expires_at       TIMESTAMPTZ NOT NULL,

    CONSTRAINT messages_dedupe_key_len CHECK (octet_length(dedupe_key) = 16),
    UNIQUE (session_id, dedupe_key)
);

-- One index per query the pipeline actually runs. Nothing speculative: at
-- 500k inserts/day the indexes are already the dominant write cost.
--   * load a session's log for the prefilter, in capture order
CREATE INDEX messages_order_idx  ON messages (session_id, capture_ordinal, seq);
--   * relationship scoring: an author's history within a channel
CREATE INDEX messages_author_idx ON messages (channel_id, author_key, sent_at);
--   * the retention prune
CREATE INDEX messages_expiry_idx ON messages (expires_at);

COMMENT ON COLUMN messages.dedupe_key IS
    'First 16 bytes of the contract digest. Truncated deliberately: collision '
    'probability over a few million rows is negligible and the full 32 bytes '
    'would cost ~32B per row across the table and its unique index.';

-- ---------------------------------------------------------------------------
-- author_sessions
-- ---------------------------------------------------------------------------
-- Presence only. No message text, ever.
--
-- This table exists because two rules in CLAUDE.md are otherwise in direct
-- conflict on Bmiss: raw chat gets short retention, and the ranking depends on
-- "kai has been at 47 of your last 50" — which a 7-day prune deletes and which
-- no Bmiss API can reconstruct.
--
-- The reconciliation is to keep *that someone was present*, which is a few
-- integers, and discard *what they said*, which is the sensitive part. It is
-- still a permanent-ish record that a handle attended a stream on a date, so it
-- carries its own retention window (channels.presence_retention_days, default a
-- year) rather than living forever.
CREATE TABLE author_sessions (
    channel_id     BIGINT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    author_key     TEXT   NOT NULL,
    session_id     BIGINT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    display_handle TEXT   NOT NULL,
    message_count  INTEGER NOT NULL,
    first_at       TIMESTAMPTZ NOT NULL,
    last_at        TIMESTAMPTZ NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (channel_id, author_key, session_id)
);

CREATE INDEX author_sessions_channel_idx ON author_sessions (channel_id, session_id);
CREATE INDEX author_sessions_expiry_idx  ON author_sessions (expires_at);

-- ---------------------------------------------------------------------------
-- optouts
-- ---------------------------------------------------------------------------
CREATE TABLE optouts (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    platform   TEXT NOT NULL CHECK (platform IN ('bmiss','twitch','youtube')),
    author_key TEXT NOT NULL,
    -- NULL means every channel on the platform.
    channel_id BIGINT REFERENCES channels(id) ON DELETE CASCADE,
    reason     TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX optouts_global_idx  ON optouts (platform, author_key)
    WHERE channel_id IS NULL;
CREATE UNIQUE INDEX optouts_channel_idx ON optouts (platform, author_key, channel_id)
    WHERE channel_id IS NOT NULL;

-- ---------------------------------------------------------------------------
-- recaps
-- ---------------------------------------------------------------------------
CREATE TABLE recaps (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id    BIGINT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    -- RESTRICT, not CASCADE: a session that produced a published recap must not
    -- be deletable out from under it.
    session_id    BIGINT NOT NULL REFERENCES sessions(id) ON DELETE RESTRICT,
    local_date    DATE NOT NULL,
    -- Two streams in one day would otherwise collide on the URL. One smallint
    -- removes a whole class of bug; the second recap lives at /...-2.
    ordinal       SMALLINT NOT NULL DEFAULT 1,

    -- 'pending' is the default on purpose. A recap is unreachable at its URL
    -- until a human approves it. This is the strongest available guard against
    -- the one bug CLAUDE.md calls product-destroying, and it costs one column.
    state         TEXT NOT NULL DEFAULT 'pending'
                  CHECK (state IN ('pending','generating','ready','failed','withdrawn')),
    visibility    TEXT NOT NULL DEFAULT 'unlisted'
                  CHECK (visibility IN ('public','unlisted')),

    -- Only the stats that mean something: unique chatters, duration, returning
    -- viewers vs last stream. Never raw view count.
    stats         JSONB NOT NULL DEFAULT '{}'::jsonb,

    -- Generation audit trail. Kept so a recap can be explained months later.
    model              TEXT,
    system_prompt_sha  BYTEA,
    candidate_set_sha  BYTEA,
    input_tokens       INTEGER,
    output_tokens      INTEGER,
    cost_usd           NUMERIC(10,6),
    rejection_count    INTEGER NOT NULL DEFAULT 0,

    error         TEXT,
    approved_at   TIMESTAMPTZ,
    generated_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    UNIQUE (session_id),
    UNIQUE (channel_id, local_date, ordinal)
);

-- Supports the per-day budget count, which is checked before any work starts.
--
-- A plain btree on created_at, not an index on (created_at::date): that cast
-- depends on the session TimeZone and so is not IMMUTABLE, which Postgres
-- refuses to index. The budget query is a half-open range scan over one day,
-- which this serves just as well.
CREATE INDEX recaps_created_at_idx ON recaps (created_at);

-- ---------------------------------------------------------------------------
-- recap_quotes
-- ---------------------------------------------------------------------------
-- One row per quoted message, with a real foreign key to a real message.
--
-- This is what makes "attribution is sacred" and "one-click yank" mechanical
-- rather than aspirational. A JSONB blob of quotes inside recaps could not be
-- foreign-keyed, could not be yanked individually, and could not be verified.
CREATE TABLE recap_quotes (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    recap_id      BIGINT NOT NULL REFERENCES recaps(id) ON DELETE CASCADE,
    -- RESTRICT is load-bearing and interacts with retention: see the prune
    -- query in the store, which excludes any message referenced from here.
    -- Without it, retention would silently destroy a published page's ability
    -- to prove what it is quoting.
    message_id    BIGINT NOT NULL REFERENCES messages(id) ON DELETE RESTRICT,

    slot          TEXT NOT NULL
                  CHECK (slot IN ('message_of_the_night','wall','turn','peak')),
    rank          SMALLINT NOT NULL,

    -- Provenance snapshot frozen at generation. Not redundancy for its own
    -- sake: at render the handler joins back to messages and compares these. A
    -- mismatch means the quote refuses to render, which is "if provenance
    -- can't be proven, it doesn't render" implemented as a mechanism rather
    -- than as a comment.
    author_handle TEXT NOT NULL,
    author_key    TEXT NOT NULL,
    text          TEXT NOT NULL,
    text_sha256   BYTEA NOT NULL,
    sent_at       TIMESTAMPTZ NOT NULL,

    -- Templated from integers by the Go side. The model never writes this.
    standing      TEXT NOT NULL DEFAULT '',

    -- The model's verdict, kept so a regression suite accumulates from real
    -- decisions rather than from invented examples.
    hostile_verdict TEXT,

    -- A yank sets this rather than deleting the row, so the removal is
    -- auditable and the message can never be re-selected.
    yanked_at     TIMESTAMPTZ,

    CONSTRAINT recap_quotes_sha_len CHECK (octet_length(text_sha256) = 32),
    UNIQUE (recap_id, slot, rank)
);

CREATE INDEX recap_quotes_message_idx ON recap_quotes (message_id);

-- ---------------------------------------------------------------------------
-- ingest_runs
-- ---------------------------------------------------------------------------
-- Capture health. The Bmiss app will update and break the node structure, and
-- this table is how that is noticed: a jump in `rejected`, or locator_level
-- drifting from 1 to 2, is the app update announcing itself before the data
-- goes bad. It is also where malformed lines go, which is what "errors handled
-- explicitly, no silent failures" requires.
CREATE TABLE ingest_runs (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id     BIGINT REFERENCES channels(id) ON DELETE SET NULL,
    session_id     BIGINT REFERENCES sessions(id) ON DELETE SET NULL,
    source         TEXT NOT NULL,
    run_id         TEXT,
    file_name      TEXT NOT NULL,
    file_sha256    BYTEA NOT NULL,
    capture_tool   TEXT,
    tool_version   TEXT,
    profile_id     TEXT,
    app_version    TEXT,
    schema_version INTEGER,

    lines_total    INTEGER NOT NULL DEFAULT 0,
    inserted       INTEGER NOT NULL DEFAULT 0,
    duplicates     INTEGER NOT NULL DEFAULT 0,
    rejected       INTEGER NOT NULL DEFAULT 0,
    rejects        JSONB NOT NULL DEFAULT '[]'::jsonb,
    notes          JSONB NOT NULL DEFAULT '[]'::jsonb,

    status         TEXT NOT NULL CHECK (status IN ('ok','partial','failed')),
    error          TEXT,
    started_at     TIMESTAMPTZ NOT NULL,
    finished_at    TIMESTAMPTZ NOT NULL,

    -- Makes re-running the ingest directory free.
    UNIQUE (file_sha256)
);

CREATE INDEX ingest_runs_session_idx ON ingest_runs (session_id);
