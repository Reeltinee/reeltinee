-- reeltinee: additive
--
-- Item ID schemes a source has moved to (migrations/sqlite/0024_item_moves.sql).
CREATE TABLE item_moves (
    source_id TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    scheme    TEXT COLLATE "C" NOT NULL,
    moved     BIGINT NOT NULL DEFAULT 0,
    moved_at  BIGINT NOT NULL,
    PRIMARY KEY (source_id, scheme)
);
