-- A series rule is its channel's, by the source's item ID, not by the
-- channel's guide ID: a source can change a channel's guide ID
-- under the same channel (Dispatcharr's Xtream output sends the channel's
-- number as epg_channel_id, so a renumber there changes it). epg_id stays
-- as the guide ID the rule was made with, which Dispatcharr keys its own
-- copy of the rule by; matching no longer reads it.
--
-- SQLite can't drop a table constraint, so the table is rebuilt with
-- UNIQUE (source_id, channel_item, title). Rules that collide on it (one
-- made again after a renumber hid the first) become the oldest, which
-- takes the others' recordings. Dropping the old table sets
-- recordings.series_id to NULL (ON DELETE SET NULL), so the links are kept
-- aside and put back.

CREATE TEMP TABLE series_keep AS
    SELECT x.id AS old_id,
        (SELECT y.id FROM recording_series y
            WHERE y.source_id = x.source_id AND y.channel_item = x.channel_item AND y.title = x.title
            ORDER BY y.created_at, y.id LIMIT 1) AS keep_id
    FROM recording_series x;

CREATE TEMP TABLE series_links AS
    SELECT r.id AS recording_id, k.keep_id AS series_id
    FROM recordings r JOIN series_keep k ON k.old_id = r.series_id;

CREATE TABLE recording_series_new (
    id           TEXT PRIMARY KEY,
    source_id    TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    channel_item TEXT NOT NULL,
    epg_id       TEXT NOT NULL,
    title        TEXT NOT NULL,
    new_only     INTEGER NOT NULL DEFAULT 0 CHECK (new_only IN (0, 1)),
    user_id      TEXT REFERENCES users(id) ON DELETE SET NULL,
    shared       INTEGER NOT NULL DEFAULT 1 CHECK (shared IN (0, 1)),
    keep_last    INTEGER NOT NULL DEFAULT 0 CHECK (keep_last >= 0),
    created_at   INTEGER NOT NULL,
    moved_at     INTEGER,
    UNIQUE (source_id, channel_item, title)
) STRICT;

INSERT INTO recording_series_new (id, source_id, channel_item, epg_id, title, new_only, user_id, shared, keep_last,
        created_at, moved_at)
    SELECT x.id, x.source_id, x.channel_item, x.epg_id, x.title, x.new_only, x.user_id, x.shared, x.keep_last,
        x.created_at, x.moved_at
    FROM recording_series x JOIN series_keep k ON k.old_id = x.id AND k.keep_id = x.id;

DROP TABLE recording_series;
ALTER TABLE recording_series_new RENAME TO recording_series;

UPDATE recordings SET series_id = (SELECT l.series_id FROM series_links l WHERE l.recording_id = recordings.id)
    WHERE id IN (SELECT recording_id FROM series_links);

DROP TABLE series_links;
DROP TABLE series_keep;
