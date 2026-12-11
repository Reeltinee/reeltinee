-- reeltinee: additive
--
-- Guide suggestions an admin dismissed (Channels & guide, Match channels):
-- a dismissed pairing of a channel and a guide channel stays off the
-- suggestion list across matcher runs. A different guide channel suggested
-- later for the same channel shows again. Times are Unix seconds.
CREATE TABLE guide_suggestion_dismissals (
    source_id    TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id      TEXT NOT NULL,
    guide_id     TEXT NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id   TEXT NOT NULL,
    dismissed_by TEXT NOT NULL DEFAULT '',
    dismissed_at INTEGER NOT NULL,
    PRIMARY KEY (source_id, item_id, guide_id, channel_id)
) STRICT;
