-- reeltinee: additive
--
-- Item ID schemes a source has moved to (catalog/moves.go): when a
-- source's item IDs change scheme (M3U channels moving to stream IDs),
-- the catalog moves what people stored under the old IDs (favorites,
-- recordings, series rules, lineup edits) once, and records it here.
-- moved is how many old IDs the source mapped. Times are Unix seconds.
CREATE TABLE item_moves (
    source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    scheme    TEXT NOT NULL,
    moved     INTEGER NOT NULL DEFAULT 0,
    moved_at  INTEGER NOT NULL,
    PRIMARY KEY (source_id, scheme)
) STRICT;
