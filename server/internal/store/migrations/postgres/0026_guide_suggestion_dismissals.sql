-- reeltinee: additive
--
-- Guide suggestions an admin dismissed (migrations/sqlite/0026_guide_suggestion_dismissals.sql).
CREATE TABLE guide_suggestion_dismissals (
    source_id    TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id      TEXT COLLATE "C" NOT NULL,
    guide_id     TEXT COLLATE "C" NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id   TEXT COLLATE "C" NOT NULL,
    dismissed_by TEXT COLLATE "C" NOT NULL DEFAULT '',
    dismissed_at BIGINT NOT NULL,
    PRIMARY KEY (source_id, item_id, guide_id, channel_id)
);
