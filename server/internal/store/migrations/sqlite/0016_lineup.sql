-- Channel and guide management (the lineup): admins edit, hide, regroup and
-- renumber channels, add XMLTV guides and match them, on top of what each
-- source sends. Edits and rules are stored apart from the source's data and
-- applied as each index is written (internal/catalog/lineup.go), so
-- re-indexing keeps them and "use the source's" is always one step away.
-- A channel is its source and the source's own item ID, the ref the rest of
-- the server uses; names, numbers and groups are presentation.
--
-- With no rows in these tables the lineup is exactly what the sources send.

-- What the source sent, for channels only, one row per channel of each
-- indexed view (including channels the lineup hides, which have no
-- catalog_items row: hidden means gone from every viewer path).
CREATE TABLE catalog_channel_src (
    source_id    TEXT NOT NULL,
    view_key     TEXT NOT NULL,
    item_id      TEXT NOT NULL,
    title        TEXT NOT NULL,
    number       REAL NOT NULL DEFAULT 0,
    category     TEXT NOT NULL DEFAULT '',
    image        TEXT NOT NULL DEFAULT '',
    epg_id       TEXT NOT NULL DEFAULT '',
    catchup_days INTEGER NOT NULL DEFAULT 0,
    remote       INTEGER NOT NULL DEFAULT 0,
    added        INTEGER NOT NULL DEFAULT 0,
    -- The rest of what the source sent, carried to the catalog row as is.
    year         INTEGER NOT NULL DEFAULT 0,
    rating       REAL NOT NULL DEFAULT 0,
    genres       TEXT NOT NULL DEFAULT '[]',
    parent_id    TEXT NOT NULL DEFAULT '',
    tmdb         TEXT NOT NULL DEFAULT '',
    imdb         TEXT NOT NULL DEFAULT '',
    tvdb         TEXT NOT NULL DEFAULT '',
    ratings      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (source_id, view_key, item_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
) STRICT;

-- Every channel indexed so far is as its source sent it.
INSERT INTO catalog_channel_src (source_id, view_key, item_id, title, number, category, image, epg_id,
        catchup_days, remote, added, year, rating, genres, parent_id, tmdb, imdb, tvdb, ratings)
    SELECT source_id, view_key, item_id, title, number, category, image, epg_id, catchup_days, remote, added,
        year, rating, genres, parent_id, tmdb, imdb, tvdb, ratings
    FROM catalog_items WHERE kind = 'channel';

-- The source groups' names, kept for the channels page when the lineup
-- empties a group (catalog_categories then leaves it out).
CREATE TABLE catalog_channel_groups (
    source_id   TEXT NOT NULL,
    view_key    TEXT NOT NULL,
    category_id TEXT NOT NULL,
    name        TEXT NOT NULL,
    position    INTEGER NOT NULL,
    PRIMARY KEY (source_id, view_key, category_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
) STRICT;

INSERT INTO catalog_channel_groups (source_id, view_key, category_id, name, position)
    SELECT source_id, view_key, category_id, name, position FROM catalog_categories WHERE kind = 'channel';

-- Custom groups and favorites lists. A group (kind 'group') takes channels
-- by rule or edit, one group per channel, and becomes a guide category ahead
-- of the source groups. A favorites list (kind 'list') holds channels picked
-- one by one from any source, in its own order and with its own names
-- (channel_list_items); a channel can be in any number of lists.
CREATE TABLE channel_groups (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL DEFAULT 'group' CHECK (kind IN ('group', 'list')),
    name        TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 100),
    position    INTEGER NOT NULL,
    number_from REAL CHECK (number_from >= 0),
    version     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE channel_list_items (
    list_id   TEXT NOT NULL REFERENCES channel_groups(id) ON DELETE CASCADE,
    source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id   TEXT NOT NULL,
    position  INTEGER NOT NULL,
    name      TEXT CHECK (length(name) BETWEEN 1 AND 200), -- NULL: the channel's own
    PRIMARY KEY (list_id, source_id, item_id)
) STRICT;

CREATE INDEX channel_list_items_order ON channel_list_items (list_id, position);

-- XMLTV guides: one row per source's own guide (source_id set, url NULL)
-- and one per extra guide added by URL, in priority order.
CREATE TABLE guide_sources (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    position    INTEGER NOT NULL,
    source_id   TEXT UNIQUE REFERENCES sources(id) ON DELETE CASCADE,
    url         TEXT,               -- secrets in it never leave the server
    allow_hosts TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allow_hosts)),
    refresh_min INTEGER NOT NULL DEFAULT 360 CHECK (refresh_min BETWEEN 15 AND 10080),
    offset_min  INTEGER NOT NULL DEFAULT 0 CHECK (offset_min BETWEEN -720 AND 720),
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    CHECK ((source_id IS NULL) <> (url IS NULL))
) STRICT;

-- One row per channel an admin edited. NULL means "not edited": the rules
-- decide, then the source.
CREATE TABLE channel_edits (
    source_id     TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id       TEXT NOT NULL,
    name          TEXT CHECK (length(name) BETWEEN 1 AND 200),
    number        REAL CHECK (number >= 0),
    group_id      TEXT REFERENCES channel_groups(id) ON DELETE SET NULL,
    image         TEXT,
    hidden        INTEGER CHECK (hidden IN (0, 1)),
    guide_mode    TEXT CHECK (guide_mode IN ('auto', 'own', 'manual', 'none')),
    guide_id      TEXT REFERENCES guide_sources(id) ON DELETE SET NULL,
    guide_channel TEXT,
    offset_min    INTEGER CHECK (offset_min BETWEEN -720 AND 720),
    placeholder   INTEGER CHECK (placeholder IN (0, 30, 60, 120, 180)),
    -- What the channel looked like when edited, to offer moving the edit
    -- to a channel that replaced it.
    seen_title    TEXT NOT NULL DEFAULT '',
    seen_category TEXT NOT NULL DEFAULT '',
    seen_epg_id   TEXT NOT NULL DEFAULT '',
    lost_at       INTEGER,          -- gone from an enabled source
    version       INTEGER NOT NULL DEFAULT 1,
    updated_at    INTEGER NOT NULL,
    updated_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
    PRIMARY KEY (source_id, item_id)
) STRICT;

-- Rules, run in order over every channel: when (up to three conditions,
-- all of which must hold), then one action. See internal/lineup.
CREATE TABLE channel_rules (
    id         TEXT PRIMARY KEY,
    position   INTEGER NOT NULL,
    enabled    INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    match      TEXT NOT NULL CHECK (json_valid(match)),
    action     TEXT NOT NULL CHECK (json_valid(action)),
    version    INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL
) STRICT;

-- The channel-name editor: text stripped from names, as a prefix, a suffix
-- or anywhere ("US| ", " HD"), for one source or every source, before rules
-- rename.
CREATE TABLE channel_name_strip (
    id        TEXT PRIMARY KEY,
    position  INTEGER NOT NULL,
    enabled   INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    source_id TEXT REFERENCES sources(id) ON DELETE CASCADE, -- NULL: every source
    text      TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 100),
    place     TEXT NOT NULL CHECK (place IN ('prefix', 'suffix', 'anywhere')),
    version   INTEGER NOT NULL DEFAULT 1
) STRICT;

-- Per source: what no rule decides, and its schedules.
CREATE TABLE channel_source_defaults (
    source_id   TEXT PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
    unmatched   TEXT NOT NULL DEFAULT 'shown' CHECK (unmatched IN ('shown', 'hidden')),
    hold_new    INTEGER NOT NULL DEFAULT 0 CHECK (hold_new IN (0, 1)),
    -- Whose logo wins: the source's, a matched guide's, or a guide's only
    -- where the source sends none.
    logos       TEXT NOT NULL DEFAULT 'source' CHECK (logos IN ('source', 'guide', 'guide_if_missing')),
    -- Minutes between index runs; NULL is the server's default.
    index_min   INTEGER CHECK (index_min BETWEEN 15 AND 10080),
    version     INTEGER NOT NULL DEFAULT 1
) STRICT;

-- Review state for new channels: persistent, not "new since the last index".
CREATE TABLE channel_review (
    source_id   TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id     TEXT NOT NULL,
    first_seen  INTEGER NOT NULL,
    reviewed_at INTEGER,            -- NULL: waiting (and hidden, if the source holds new channels)
    PRIMARY KEY (source_id, item_id)
) STRICT;

-- Each guide's <channel> list, rewritten per fetch, for matching and the
-- mapping page's search. Programs stay in memory.
CREATE TABLE guide_channels (
    guide_id   TEXT NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id TEXT NOT NULL,
    names      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(names)),
    norm_name  TEXT NOT NULL DEFAULT '',
    lcn        TEXT NOT NULL DEFAULT '',
    icon       TEXT NOT NULL DEFAULT '',
    programs   INTEGER NOT NULL DEFAULT 0,
    last_stop  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (guide_id, channel_id)
) STRICT;

CREATE INDEX guide_channels_name ON guide_channels (guide_id, norm_name);
CREATE INDEX guide_channels_lcn  ON guide_channels (guide_id, lcn) WHERE lcn <> '';

-- Every guide fetch; errors are redacted before they are stored.
CREATE TABLE guide_runs (
    id       INTEGER PRIMARY KEY,
    guide_id TEXT NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    started  INTEGER NOT NULL,
    finished INTEGER NOT NULL,
    error    TEXT NOT NULL DEFAULT '',
    bytes    INTEGER NOT NULL DEFAULT 0,
    programs INTEGER NOT NULL DEFAULT 0,
    channels INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX guide_runs_guide ON guide_runs (guide_id, id);

-- The matcher's result per channel: which guide's channel feeds it.
-- No row: the channel's own guide, by its own EPG ID, as before.
CREATE TABLE channel_guides (
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT NOT NULL,
    guide_id   TEXT REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id TEXT NOT NULL DEFAULT '',
    method     TEXT NOT NULL CHECK (method IN ('guide_id', 'name', 'number', 'fuzzy', 'manual')),
    score      INTEGER NOT NULL DEFAULT 100,
    PRIMARY KEY (source_id, item_id)
) STRICT;

-- Similar-name suggestions, scored in the background, for channels with no
-- guide; nothing here applies until an admin accepts it.
CREATE TABLE guide_suggestions (
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT NOT NULL,
    guide_id   TEXT NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id TEXT NOT NULL,
    score      INTEGER NOT NULL CHECK (score BETWEEN 0 AND 100),
    PRIMARY KEY (source_id, item_id)
) STRICT;

-- Find-and-replace fixes on program titles and descriptions, in order, for
-- one guide or every guide.
CREATE TABLE program_fixes (
    id       TEXT PRIMARY KEY,
    position INTEGER NOT NULL,
    enabled  INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    guide_id TEXT REFERENCES guide_sources(id) ON DELETE CASCADE, -- NULL: every guide
    field    TEXT NOT NULL CHECK (field IN ('title', 'description', 'both')),
    find     TEXT NOT NULL CHECK (length(find) BETWEEN 1 AND 500),
    replace  TEXT NOT NULL DEFAULT '' CHECK (length(replace) <= 500),
    regex    INTEGER NOT NULL DEFAULT 0 CHECK (regex IN (0, 1)),
    version  INTEGER NOT NULL DEFAULT 1
) STRICT;

-- Backup streams: when a channel fails to start, its backups are tried in
-- order. A channel used as a backup stays in its own source's lineup unless
-- the lineup hides it.
CREATE TABLE channel_backups (
    source_id        TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id          TEXT NOT NULL,
    position         INTEGER NOT NULL,
    backup_source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    backup_item_id   TEXT NOT NULL,
    PRIMARY KEY (source_id, item_id, backup_source_id, backup_item_id)
) STRICT;

-- Every channel indexed so far has been seen and needs no review.
INSERT INTO channel_review (source_id, item_id, first_seen, reviewed_at)
    SELECT DISTINCT source_id, item_id, unixepoch(), unixepoch() FROM catalog_channel_src
    WHERE source_id IN (SELECT id FROM sources);
