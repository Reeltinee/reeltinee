-- The catalog index (internal/catalog): every source's channels, films and
-- series, so lists and search read SQLite instead of asking each source per
-- page. A shared source is indexed once, under view_key ''; a per-user source
-- once per view, a set of users whose whole policy on the source matches.
-- Times are Unix seconds; 0 means unknown.

-- A (source, view) slice that has been indexed successfully at least once.
-- Items and categories hang off it, so dropping a view or a source drops its
-- slice. source_kind and per_user decide which copy of a film wins (see
-- catalog_items.dedup_key).
CREATE TABLE catalog_views (
    source_id   TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    view_key    TEXT NOT NULL,
    source_kind TEXT NOT NULL,
    per_user    INTEGER NOT NULL CHECK (per_user IN (0, 1)),
    -- The last successful index, and how many items it holds.
    indexed_at  INTEGER NOT NULL,
    items       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, view_key)
) STRICT;

CREATE TABLE catalog_items (
    id         INTEGER PRIMARY KEY, -- internal; the FTS row ID
    source_id  TEXT NOT NULL,
    view_key   TEXT NOT NULL,
    item_id    TEXT NOT NULL,       -- the source's own ID
    kind       TEXT NOT NULL,       -- channel, movie, series
    title      TEXT NOT NULL,
    -- Lowercase, without an "XX - " country prefix or a leading article.
    sort_title TEXT NOT NULL,
    -- From the source, else from a trailing "(YYYY)" in the title.
    year       INTEGER NOT NULL DEFAULT 0,
    category   TEXT NOT NULL DEFAULT '',
    number     REAL NOT NULL DEFAULT 0,
    image      TEXT NOT NULL DEFAULT '',
    rating     REAL NOT NULL DEFAULT 0,
    genres     TEXT NOT NULL DEFAULT '[]',
    added      INTEGER NOT NULL DEFAULT 0,
    parent_id  TEXT NOT NULL DEFAULT '',
    epg_id     TEXT NOT NULL DEFAULT '',
    tmdb       TEXT NOT NULL DEFAULT '',
    imdb       TEXT NOT NULL DEFAULT '',
    tvdb       TEXT NOT NULL DEFAULT '',
    -- Copies of one film or series share a dedup_key (computed at index time
    -- across every source and view); dup is 1 when the group has more than
    -- one member, so queries only look for a better copy where one exists.
    dedup_key  TEXT NOT NULL,
    dup        INTEGER NOT NULL DEFAULT 0 CHECK (dup IN (0, 1)),
    -- A hash of the row's content, so a re-index rewrites only what changed.
    row_hash   INTEGER NOT NULL,
    -- When this row was last written.
    indexed_at INTEGER NOT NULL,
    UNIQUE (source_id, view_key, item_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
) STRICT;

-- One index per sort, each led by the slice and kind, so a page is an index
-- range scan per (source, view) the caller may see.
CREATE INDEX catalog_items_title    ON catalog_items (source_id, view_key, kind, sort_title, item_id);
CREATE INDEX catalog_items_added    ON catalog_items (source_id, view_key, kind, added, item_id);
CREATE INDEX catalog_items_year     ON catalog_items (source_id, view_key, kind, year, item_id);
CREATE INDEX catalog_items_rating   ON catalog_items (source_id, view_key, kind, rating, item_id);
CREATE INDEX catalog_items_number   ON catalog_items (source_id, view_key, kind, number, item_id);
CREATE INDEX catalog_items_category ON catalog_items (source_id, view_key, kind, category, sort_title);
CREATE INDEX catalog_items_dedup    ON catalog_items (dedup_key) WHERE dup = 1;
CREATE INDEX catalog_items_tmdb     ON catalog_items (kind, tmdb) WHERE tmdb <> '';
CREATE INDEX catalog_items_imdb     ON catalog_items (kind, imdb) WHERE imdb <> '';
CREATE INDEX catalog_items_tvdb     ON catalog_items (kind, tvdb) WHERE tvdb <> '';

-- Title search. Contentless: the rows live in catalog_items, kept in step by
-- the triggers below (which also fire on cascading deletes).
CREATE VIRTUAL TABLE catalog_fts USING fts5 (
    title,
    content = '',
    contentless_delete = 1,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER catalog_items_fts_insert AFTER INSERT ON catalog_items BEGIN
    INSERT INTO catalog_fts (rowid, title) VALUES (new.id, new.title);
END;

CREATE TRIGGER catalog_items_fts_delete AFTER DELETE ON catalog_items BEGIN
    DELETE FROM catalog_fts WHERE rowid = old.id;
END;

-- Categories (IPTV categories, library IDs) per slice. IDs are unique per
-- kind only: Xtream numbers live, film and series categories separately.
CREATE TABLE catalog_categories (
    source_id   TEXT NOT NULL,
    view_key    TEXT NOT NULL,
    kind        TEXT NOT NULL,
    category_id TEXT NOT NULL,
    name        TEXT NOT NULL,
    position    INTEGER NOT NULL, -- the source's order
    items       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, view_key, kind, category_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
) STRICT;

-- Every index run, successful or not; the last few per slice are kept.
CREATE TABLE catalog_runs (
    id        INTEGER PRIMARY KEY,
    source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    view_key  TEXT NOT NULL,
    started   INTEGER NOT NULL,
    finished  INTEGER NOT NULL,
    -- Empty on success. On failure the previous index stays.
    error     TEXT NOT NULL DEFAULT '',
    items     INTEGER NOT NULL DEFAULT 0,
    -- Rows inserted, rewritten or removed.
    changed   INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX catalog_runs_slice ON catalog_runs (source_id, view_key, id);
