-- Reeltinee's own recorder (internal/recorder), which writes a recording's
-- HLS segments straight to an S3 bucket as they finish. Times are Unix
-- seconds. A recording's upstream_id in `recordings` is its id here
-- ("n-..."); its objects are <prefix><id>/ in the bucket.

CREATE TABLE native_recordings (
    id              TEXT PRIMARY KEY,
    source_id       TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    channel_item    TEXT NOT NULL,
    start           INTEGER NOT NULL,
    stop            INTEGER NOT NULL,
    state           TEXT NOT NULL,
    title           TEXT NOT NULL DEFAULT '',
    subtitle        TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    epg_id          TEXT NOT NULL DEFAULT '',
    programme_start INTEGER NOT NULL DEFAULT 0,
    -- What has been uploaded: the segments' bytes and length.
    bytes           INTEGER NOT NULL DEFAULT 0,
    duration_ms     INTEGER NOT NULL DEFAULT 0,
    -- FFmpeg runs so far; each after the first follows a break in the
    -- stream and starts with a discontinuity.
    runs            INTEGER NOT NULL DEFAULT 0,
    error           TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
) STRICT;

CREATE INDEX native_recordings_source ON native_recordings(source_id);
CREATE INDEX native_recordings_due ON native_recordings(state, start);

-- The segments uploaded, in playback order.
CREATE TABLE native_segments (
    recording_id  TEXT NOT NULL REFERENCES native_recordings(id) ON DELETE CASCADE,
    seq           INTEGER NOT NULL,
    name          TEXT NOT NULL,
    duration_ms   INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    discontinuity INTEGER NOT NULL DEFAULT 0 CHECK (discontinuity IN (0, 1)),
    PRIMARY KEY (recording_id, seq)
) STRICT;

-- A series rule Dispatcharr kept before the source moved to Reeltinee's
-- recorder: set once Reeltinee has removed it there, so the airings are
-- recorded once, by Reeltinee.
ALTER TABLE recording_series ADD COLUMN moved_at INTEGER;
