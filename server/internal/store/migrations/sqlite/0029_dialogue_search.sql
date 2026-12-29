-- reeltinee: additive
--
-- Dialogue search: the lines spoken in films and episodes, from one text
-- subtitle of each, so a remembered line finds the title and the moment
-- (api/dialogue.go indexes them, catalog/dialogue.go searches them).
--
-- dialogue_items is one row per film or episode the indexer has looked at,
-- whether it found a subtitle (status 'indexed'), none it can use ('none':
-- no text subtitle in a language it reads, or media the source streams
-- from elsewhere, which it never touches) or failed ('failed', tried again
-- from retry_at). catalog_item is the catalog row a person must be allowed
-- to see for its lines to be found: the film itself, or an episode's
-- series. stamp is what the catalog said of the item when it was indexed;
-- another one indexes it again. The title, series title, numbers and image
-- are kept for an episode, which has no catalog row of its own.
CREATE TABLE dialogue_items (
    id             INTEGER PRIMARY KEY,
    source_id      TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id        TEXT NOT NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('movie', 'episode')),
    catalog_item   TEXT NOT NULL,
    title          TEXT NOT NULL DEFAULT '',
    series_title   TEXT NOT NULL DEFAULT '',
    season         INTEGER NOT NULL DEFAULT 0,
    episode        INTEGER NOT NULL DEFAULT 0,
    image          TEXT NOT NULL DEFAULT '',
    added          INTEGER NOT NULL DEFAULT 0,
    stamp          TEXT NOT NULL DEFAULT '',
    version_id     TEXT NOT NULL DEFAULT '',
    language       TEXT NOT NULL DEFAULT '',
    subtitle_index INTEGER,
    status         TEXT NOT NULL CHECK (status IN ('indexed', 'none', 'failed')),
    cues           INTEGER NOT NULL DEFAULT 0,
    indexed_at     INTEGER NOT NULL,
    retry_at       INTEGER,
    UNIQUE (source_id, item_id)
);

CREATE INDEX dialogue_items_catalog ON dialogue_items (source_id, catalog_item);

-- One subtitle cue each, its text without markup, in start order per item.
-- Cues hang off dialogue_items by its row ID rather than by the source's
-- item ID, so a source's new ID scheme moves one row (catalog/moves.go),
-- not every line.
CREATE TABLE dialogue_cues (
    id       INTEGER PRIMARY KEY,
    item     INTEGER NOT NULL REFERENCES dialogue_items(id) ON DELETE CASCADE,
    start_ms INTEGER NOT NULL,
    end_ms   INTEGER NOT NULL,
    text     TEXT NOT NULL
);

CREATE INDEX dialogue_cues_item ON dialogue_cues (item, start_ms);

-- The lines' words: FTS5 over dialogue_cues' text (external content, so
-- the text is stored once), kept in step by the triggers below, which
-- fire on cascading deletes too. Tokenized as the title search is.
CREATE VIRTUAL TABLE dialogue_fts USING fts5 (
    text,
    content = 'dialogue_cues',
    content_rowid = 'id',
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER dialogue_cues_fts_insert AFTER INSERT ON dialogue_cues BEGIN
    INSERT INTO dialogue_fts (rowid, text) VALUES (new.id, new.text);
END;

CREATE TRIGGER dialogue_cues_fts_delete AFTER DELETE ON dialogue_cues BEGIN
    INSERT INTO dialogue_fts (dialogue_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;
