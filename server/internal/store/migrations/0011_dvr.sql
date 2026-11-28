-- The DVR (see internal/api/dvr.go). Recording happens in a source's
-- recorder (Dispatcharr's DVR); Klieg keeps who asked for each recording,
-- who may see it, and when it finished, for its retention. Times are Unix
-- seconds.

-- A series rule: every airing of a programme on a channel, or only the
-- new ones. The recorder keeps the rule itself; Klieg adopts the
-- recordings it makes (same source, guide ID and title).
CREATE TABLE recording_series (
    id           TEXT PRIMARY KEY,
    source_id    TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    channel_item TEXT NOT NULL,
    epg_id       TEXT NOT NULL,
    title        TEXT NOT NULL,
    new_only     INTEGER NOT NULL DEFAULT 0 CHECK (new_only IN (0, 1)),
    user_id      TEXT REFERENCES users(id) ON DELETE SET NULL,
    shared       INTEGER NOT NULL DEFAULT 1 CHECK (shared IN (0, 1)),
    -- Keep only the newest keep_last finished episodes (by airing),
    -- instead of the server's retention in days; 0 follows the server.
    keep_last    INTEGER NOT NULL DEFAULT 0 CHECK (keep_last >= 0),
    created_at   INTEGER NOT NULL,
    UNIQUE (source_id, epg_id, title)
) STRICT;

-- A recording Klieg asked for, or a series rule's. upstream_id is the
-- recorder's ID; state, start, stop and bytes follow the recorder's.
CREATE TABLE recordings (
    id              TEXT PRIMARY KEY,
    source_id       TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    upstream_id     TEXT NOT NULL,
    channel_item    TEXT NOT NULL,
    user_id         TEXT REFERENCES users(id) ON DELETE SET NULL,
    shared          INTEGER NOT NULL DEFAULT 1 CHECK (shared IN (0, 1)),
    series_id       TEXT REFERENCES recording_series(id) ON DELETE SET NULL,
    title           TEXT NOT NULL DEFAULT '',
    subtitle        TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    epg_id          TEXT NOT NULL DEFAULT '',
    -- The guide's airing, without padding; start and stop include it.
    programme_start INTEGER NOT NULL,
    programme_stop  INTEGER NOT NULL,
    start           INTEGER NOT NULL,
    stop            INTEGER NOT NULL,
    state           TEXT NOT NULL,
    bytes           INTEGER NOT NULL DEFAULT 0,
    -- When it stopped being written; retention counts from here.
    finished_at     INTEGER,
    -- Set once Klieg has asked the recorder to skip commercials.
    comskip_at      INTEGER,
    created_at      INTEGER NOT NULL,
    UNIQUE (source_id, upstream_id)
) STRICT;

CREATE INDEX recordings_airing ON recordings(source_id, channel_item, programme_start);
CREATE INDEX recordings_user ON recordings(user_id);

-- Users who may record when the server's "record" setting is per_user.
CREATE TABLE dvr_recorders (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL
) STRICT;
