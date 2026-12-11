-- The Postgres schema at version 18: SQLite's migrations 1 to 18 in one
-- (migrations/sqlite). Later versions add one file to each directory, with
-- the same number and effect.
--
-- Types follow SQLite's: INTEGER is BIGINT, REAL is DOUBLE PRECISION, BLOB
-- is BYTEA, and text sorts bytewise (COLLATE "C") as SQLite's BINARY does,
-- whatever the database's own locale. Usernames and group names compare
-- without regard to case (SQLite's NOCASE) through the nocase collation.
--
-- The functions and the operator below give Postgres the parts of SQLite's
-- dialect the queries use, so a query has one text for both databases.

CREATE EXTENSION IF NOT EXISTS unaccent;

-- SQLite's NOCASE, for usernames and group names: case-insensitive,
-- accent-sensitive. Needs a Postgres built with ICU.
CREATE COLLATION nocase (provider = icu, locale = 'und-u-ks-level2', deterministic = false);

-- unixepoch(): now, in seconds since 1970.
CREATE FUNCTION unixepoch() RETURNS bigint
    LANGUAGE sql STABLE PARALLEL SAFE
    AS $$ SELECT CAST(floor(EXTRACT(EPOCH FROM now())) AS bigint) $$;

-- json_each(text): the elements of a JSON array, in order (any other JSON
-- value is one row with a NULL key, and SQL NULL none, as in SQLite): key is
-- the index from 0, value a scalar's SQL text (true is 1, false 0, null NULL, as
-- SQLite has them) or a nested array's or object's JSON. Compare value with
-- a number through CAST.
CREATE FUNCTION json_each(doc text, OUT key bigint, OUT value text) RETURNS SETOF record
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT CASE WHEN x.arr THEN e.o - 1 END, CASE jsonb_typeof(e.v)
            WHEN 'string' THEN e.v #>> '{}'
            WHEN 'boolean' THEN CASE WHEN e.v = 'true'::jsonb THEN '1' ELSE '0' END
            WHEN 'null' THEN NULL
            ELSE e.v::text END
    FROM (SELECT doc::jsonb AS d, jsonb_typeof(doc::jsonb) = 'array' AS arr WHERE doc IS NOT NULL) x,
        jsonb_array_elements(CASE WHEN x.arr THEN x.d ELSE jsonb_build_array(x.d) END) WITH ORDINALITY AS e(v, o)
    $$;

-- text ->> index, text ->> '$.path' or text ->> 'key': SQLite's ->> on
-- JSON held as text, giving SQL text as json_each's value does.
CREATE FUNCTION reeltinee_json_get(doc text, idx bigint) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT CASE jsonb_typeof(v)
            WHEN 'string' THEN v #>> '{}'
            WHEN 'boolean' THEN CASE WHEN v = 'true'::jsonb THEN '1' ELSE '0' END
            WHEN 'null' THEN NULL
            ELSE v::text END
    FROM (SELECT doc::jsonb -> CAST(idx AS integer) AS v) x
    $$;

CREATE FUNCTION reeltinee_json_get(doc text, path text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT CASE jsonb_typeof(v)
            WHEN 'string' THEN v #>> '{}'
            WHEN 'boolean' THEN CASE WHEN v = 'true'::jsonb THEN '1' ELSE '0' END
            WHEN 'null' THEN NULL
            ELSE v::text END
    FROM (SELECT CASE WHEN path LIKE '$%'
            THEN jsonb_path_query_first(doc::jsonb, path::jsonpath)
            ELSE doc::jsonb -> path END AS v) x
    $$;

CREATE FUNCTION reeltinee_json_get(doc text, idx integer) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$ SELECT reeltinee_json_get(doc, CAST(idx AS bigint)) $$;

CREATE OPERATOR ->> (LEFTARG = text, RIGHTARG = bigint, FUNCTION = reeltinee_json_get);
CREATE OPERATOR ->> (LEFTARG = text, RIGHTARG = integer, FUNCTION = reeltinee_json_get);
CREATE OPERATOR ->> (LEFTARG = text, RIGHTARG = text, FUNCTION = reeltinee_json_get);

-- json_extract(text, '$.path'): as ->> above.
CREATE FUNCTION json_extract(doc text, path text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$ SELECT reeltinee_json_get(doc, path) $$;

-- kidslower(text): lower case for every script, not only ASCII (the
-- catalog registers the same function with SQLite).
CREATE FUNCTION kidslower(t text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$ SELECT lower(t COLLATE "und-x-icu") $$;

-- Title search (SQLite's catalog_fts, FTS5 with unicode61 remove_diacritics):
-- words are runs of letters and digits, without accents, in any case, so
-- "Ocean's" is ocean and s, and "S.W.A.T." is s, w, a and t, as in FTS5.
CREATE FUNCTION reeltinee_words(t text) RETURNS text
    LANGUAGE sql STABLE PARALLEL SAFE
    AS $$ SELECT regexp_replace(unaccent(t), '[^[:alnum:]]+', ' ', 'g') $$;

CREATE FUNCTION reeltinee_fts(t text) RETURNS tsvector
    LANGUAGE sql STABLE PARALLEL SAFE
    AS $$ SELECT to_tsvector('simple', reeltinee_words(t)) $$;

-- reeltinee_tsquery('ocean s'): every word, each as a prefix.
CREATE FUNCTION reeltinee_tsquery(q text) RETURNS tsquery
    LANGUAGE sql STABLE PARALLEL SAFE
    AS $$ SELECT COALESCE(to_tsquery('simple', string_agg(quote_literal(lower(w)) || ':*', ' & ')), to_tsquery('simple', ''))
          FROM regexp_split_to_table(trim(reeltinee_words(q)), ' ') AS w WHERE w <> '' $$;

CREATE TABLE users (
    id           TEXT COLLATE "C" PRIMARY KEY,
    username     TEXT COLLATE nocase NOT NULL UNIQUE,
    display_name TEXT COLLATE "C" NOT NULL DEFAULT '',
    email        TEXT COLLATE "C" NOT NULL DEFAULT '',
    is_admin     BIGINT NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
    disabled     BIGINT NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
    created_at   BIGINT NOT NULL DEFAULT unixepoch(),
    updated_at   BIGINT NOT NULL DEFAULT unixepoch()
, oidc_revoked_at BIGINT);

CREATE TABLE groups (
    id         TEXT COLLATE "C" PRIMARY KEY,
    name       TEXT COLLATE nocase NOT NULL UNIQUE,
    -- Group name at the OIDC provider that maps to this group, if any.
    oidc_group TEXT COLLATE "C" UNIQUE,
    policy     TEXT COLLATE "C" NOT NULL DEFAULT '{}' CHECK (policy IS JSON),
    created_at BIGINT NOT NULL DEFAULT unixepoch()
);

CREATE TABLE group_members (
    group_id TEXT COLLATE "C" NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id  TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX group_members_user ON group_members(user_id);

CREATE TABLE sources (
    id         TEXT COLLATE "C" PRIMARY KEY,
    kind       TEXT COLLATE "C" NOT NULL,
    name       TEXT COLLATE "C" NOT NULL,
    enabled    BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    position   BIGINT NOT NULL DEFAULT 0,
    config     TEXT COLLATE "C" NOT NULL DEFAULT '{}' CHECK (config IS JSON),
    created_at BIGINT NOT NULL DEFAULT unixepoch(),
    updated_at BIGINT NOT NULL DEFAULT unixepoch()
, allow_hosts TEXT COLLATE "C" NOT NULL DEFAULT '[]' CHECK (allow_hosts IS JSON), version BIGINT NOT NULL DEFAULT 0);

CREATE TABLE source_accounts (
    source_id  TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    user_id    TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id TEXT COLLATE "C" NOT NULL,
    PRIMARY KEY (source_id, user_id)
);

CREATE TABLE settings (
    key   TEXT COLLATE "C" PRIMARY KEY,
    value TEXT COLLATE "C" NOT NULL CHECK (value IS JSON)
);

CREATE TABLE passwords (
    user_id    TEXT COLLATE "C" PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    hash       TEXT COLLATE "C" NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE identities (
    issuer        TEXT COLLATE "C" NOT NULL,
    subject       TEXT COLLATE "C" NOT NULL,
    user_id       TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at    BIGINT NOT NULL,
    last_login_at BIGINT NOT NULL,
    refresh_token TEXT COLLATE "C",
    checked_at    BIGINT NOT NULL, email TEXT COLLATE "C",
    PRIMARY KEY (issuer, subject)
);

CREATE INDEX identities_user ON identities(user_id);

CREATE TABLE sessions (
    id           TEXT COLLATE "C" PRIMARY KEY,
    user_id      TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    method       TEXT COLLATE "C" NOT NULL CHECK (method IN ('password', 'oidc', 'pairing')),
    device_name  TEXT COLLATE "C" NOT NULL DEFAULT '',
    device_kind  TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL,
    last_seen_at BIGINT NOT NULL,
    expires_at   BIGINT NOT NULL,
    -- When the person last proved who they are (password, provider
    -- auth_time; for a paired TV, its approver's): admin actions need it
    -- within the hour.
    last_auth_at BIGINT NOT NULL
);

CREATE INDEX sessions_user ON sessions(user_id);

CREATE INDEX sessions_expires ON sessions(expires_at);

CREATE TABLE refresh_tokens (
    hash       BYTEA PRIMARY KEY,
    session_id TEXT COLLATE "C" NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    issued_at  BIGINT NOT NULL,
    rotated_at BIGINT
);

CREATE INDEX refresh_tokens_session ON refresh_tokens(session_id);

CREATE UNIQUE INDEX refresh_tokens_current ON refresh_tokens(session_id) WHERE rotated_at IS NULL;

CREATE INDEX refresh_tokens_rotated ON refresh_tokens(rotated_at) WHERE rotated_at IS NOT NULL;

CREATE TABLE access_tokens (
    hash       BYTEA PRIMARY KEY,
    session_id TEXT COLLATE "C" NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    expires_at BIGINT NOT NULL
);

CREATE INDEX access_tokens_session ON access_tokens(session_id);

CREATE INDEX access_tokens_expires ON access_tokens(expires_at);

CREATE TABLE pairings (
    id          TEXT COLLATE "C" PRIMARY KEY,
    code_hash   BYTEA NOT NULL UNIQUE,
    secret_hash BYTEA NOT NULL UNIQUE,
    device_name TEXT COLLATE "C" NOT NULL DEFAULT '',
    device_kind TEXT COLLATE "C" NOT NULL DEFAULT '',
    status      TEXT COLLATE "C" NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'released')),
    user_id     TEXT COLLATE "C" REFERENCES users(id) ON DELETE CASCADE,
    approved_at BIGINT,
    -- The approving session's last_auth_at: a TV is never fresher than the
    -- device that let it in.
    approver_auth_at BIGINT,
    created_at  BIGINT NOT NULL,
    expires_at  BIGINT NOT NULL
);

CREATE INDEX pairings_expires ON pairings(expires_at);

CREATE TABLE catalog_views (
    source_id   TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    view_key    TEXT COLLATE "C" NOT NULL,
    source_kind TEXT COLLATE "C" NOT NULL,
    per_user    BIGINT NOT NULL CHECK (per_user IN (0, 1)),
    -- The last successful index, and how many items it holds.
    indexed_at  BIGINT NOT NULL,
    items       BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, view_key)
);

CREATE TABLE catalog_items (
    id         BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, -- internal; the FTS row ID
    source_id  TEXT COLLATE "C" NOT NULL,
    view_key   TEXT COLLATE "C" NOT NULL,
    item_id    TEXT COLLATE "C" NOT NULL,       -- the source's own ID
    kind       TEXT COLLATE "C" NOT NULL,       -- channel, movie, series
    title      TEXT COLLATE "C" NOT NULL,
    -- Lowercase, without an "XX - " country prefix or a leading article.
    sort_title TEXT COLLATE "C" NOT NULL,
    -- From the source, else from a trailing "(YYYY)" in the title.
    year       BIGINT NOT NULL DEFAULT 0,
    category   TEXT COLLATE "C" NOT NULL DEFAULT '',
    number     DOUBLE PRECISION NOT NULL DEFAULT 0,
    image      TEXT COLLATE "C" NOT NULL DEFAULT '',
    rating     DOUBLE PRECISION NOT NULL DEFAULT 0,
    genres     TEXT COLLATE "C" NOT NULL DEFAULT '[]',
    added      BIGINT NOT NULL DEFAULT 0,
    parent_id  TEXT COLLATE "C" NOT NULL DEFAULT '',
    epg_id     TEXT COLLATE "C" NOT NULL DEFAULT '',
    tmdb       TEXT COLLATE "C" NOT NULL DEFAULT '',
    imdb       TEXT COLLATE "C" NOT NULL DEFAULT '',
    tvdb       TEXT COLLATE "C" NOT NULL DEFAULT '',
    -- Copies of one film or series share a dedup_key (computed at index time
    -- across every source and view); dup is 1 when the group has more than
    -- one member, so queries only look for a better copy where one exists.
    dedup_key  TEXT COLLATE "C" NOT NULL,
    dup        BIGINT NOT NULL DEFAULT 0 CHECK (dup IN (0, 1)),
    -- A hash of the row's content, so a re-index rewrites only what changed.
    row_hash   BIGINT NOT NULL,
    -- When this row was last written.
    indexed_at BIGINT NOT NULL, catchup_days BIGINT NOT NULL DEFAULT 0, remote BIGINT NOT NULL DEFAULT 0 CHECK (remote IN (0, 1)), ratings TEXT COLLATE "C" NOT NULL DEFAULT '', content_rating TEXT COLLATE "C" NOT NULL DEFAULT '', content_age BIGINT NOT NULL DEFAULT -1,
    UNIQUE (source_id, view_key, item_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
);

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

CREATE TABLE catalog_categories (
    source_id   TEXT COLLATE "C" NOT NULL,
    view_key    TEXT COLLATE "C" NOT NULL,
    kind        TEXT COLLATE "C" NOT NULL,
    category_id TEXT COLLATE "C" NOT NULL,
    name        TEXT COLLATE "C" NOT NULL,
    position    BIGINT NOT NULL, -- the source's order
    items       BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, view_key, kind, category_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
);

CREATE TABLE catalog_runs (
    id         BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    source_id TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    view_key  TEXT COLLATE "C" NOT NULL,
    started   BIGINT NOT NULL,
    finished  BIGINT NOT NULL,
    -- Empty on success. On failure the previous index stays.
    error     TEXT COLLATE "C" NOT NULL DEFAULT '',
    items     BIGINT NOT NULL DEFAULT 0,
    -- Rows inserted, rewritten or removed.
    changed   BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX catalog_runs_slice ON catalog_runs (source_id, view_key, id);

CREATE TABLE watch_state (
    user_id     TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id   TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id     TEXT COLLATE "C" NOT NULL,
    position_ms BIGINT NOT NULL,
    duration_ms BIGINT NOT NULL,
    played      BIGINT NOT NULL DEFAULT 0 CHECK (played IN (0, 1)),
    updated_at  BIGINT NOT NULL,
    PRIMARY KEY (user_id, source_id, item_id)
);

CREATE INDEX watch_state_continue ON watch_state(user_id, updated_at DESC);

CREATE TABLE favorites (
    user_id    TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id  TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT COLLATE "C" NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (user_id, source_id, item_id)
);

CREATE TABLE live_views (
    user_id   TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id   TEXT COLLATE "C" NOT NULL,
    count     BIGINT NOT NULL DEFAULT 0 CHECK (count >= 0),
    last_at   BIGINT NOT NULL,
    PRIMARY KEY (user_id, source_id, item_id)
);

CREATE TABLE pending_source_accounts (
    source_id  TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    email      TEXT COLLATE "C" NOT NULL,
    account_id TEXT COLLATE "C" NOT NULL,
    created_at BIGINT NOT NULL DEFAULT unixepoch(),
    PRIMARY KEY (source_id, email)
);

CREATE INDEX pending_source_accounts_email ON pending_source_accounts(email);

CREATE TABLE user_preferences (
    user_id    TEXT COLLATE "C" PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    value      TEXT COLLATE "C" NOT NULL CHECK (value IS JSON),
    updated_at BIGINT NOT NULL DEFAULT unixepoch()
);

CREATE TABLE external_ratings (
    key        TEXT COLLATE "C" PRIMARY KEY,
    ratings    TEXT COLLATE "C" CHECK (ratings IS NULL OR ratings IS JSON),
    fetched_at BIGINT NOT NULL
);

CREATE INDEX external_ratings_fetched ON external_ratings (fetched_at);

CREATE TABLE recording_series (
    id           TEXT COLLATE "C" PRIMARY KEY,
    source_id    TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    channel_item TEXT COLLATE "C" NOT NULL,
    epg_id       TEXT COLLATE "C" NOT NULL,
    title        TEXT COLLATE "C" NOT NULL,
    new_only     BIGINT NOT NULL DEFAULT 0 CHECK (new_only IN (0, 1)),
    user_id      TEXT COLLATE "C" REFERENCES users(id) ON DELETE SET NULL,
    shared       BIGINT NOT NULL DEFAULT 1 CHECK (shared IN (0, 1)),
    keep_last    BIGINT NOT NULL DEFAULT 0 CHECK (keep_last >= 0),
    created_at   BIGINT NOT NULL,
    moved_at     BIGINT,
    UNIQUE (source_id, channel_item, title)
);

CREATE TABLE recordings (
    id              TEXT COLLATE "C" PRIMARY KEY,
    source_id       TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    upstream_id     TEXT COLLATE "C" NOT NULL,
    channel_item    TEXT COLLATE "C" NOT NULL,
    user_id         TEXT COLLATE "C" REFERENCES users(id) ON DELETE SET NULL,
    shared          BIGINT NOT NULL DEFAULT 1 CHECK (shared IN (0, 1)),
    series_id       TEXT COLLATE "C" REFERENCES recording_series(id) ON DELETE SET NULL,
    title           TEXT COLLATE "C" NOT NULL DEFAULT '',
    subtitle        TEXT COLLATE "C" NOT NULL DEFAULT '',
    description     TEXT COLLATE "C" NOT NULL DEFAULT '',
    epg_id          TEXT COLLATE "C" NOT NULL DEFAULT '',
    -- The guide's airing, without padding; start and stop include it.
    programme_start BIGINT NOT NULL,
    programme_stop  BIGINT NOT NULL,
    start           BIGINT NOT NULL,
    stop            BIGINT NOT NULL,
    state           TEXT COLLATE "C" NOT NULL,
    bytes           BIGINT NOT NULL DEFAULT 0,
    -- When it stopped being written; retention counts from here.
    finished_at     BIGINT,
    -- Set once Klieg has asked the recorder to skip commercials.
    comskip_at      BIGINT,
    created_at      BIGINT NOT NULL,
    UNIQUE (source_id, upstream_id)
);

CREATE INDEX recordings_airing ON recordings(source_id, channel_item, programme_start);

CREATE INDEX recordings_user ON recordings(user_id);

CREATE TABLE dvr_recorders (
    user_id    TEXT COLLATE "C" PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    created_at BIGINT NOT NULL
);

CREATE TABLE agent_tokens (
    id          TEXT COLLATE "C" PRIMARY KEY,
    name        TEXT COLLATE "C" NOT NULL,
    user_id     TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    hash        BYTEA NOT NULL UNIQUE,
    can_record  BIGINT NOT NULL DEFAULT 1 CHECK (can_record IN (0, 1)),
    per_minute  BIGINT NOT NULL DEFAULT 60 CHECK (per_minute BETWEEN 1 AND 600),
    source      TEXT COLLATE "C" NOT NULL CHECK (source IN ('env', 'app')),
    created_by  TEXT COLLATE "C" REFERENCES users(id) ON DELETE SET NULL,
    created_at  BIGINT NOT NULL,
    used_at     BIGINT,
    revoked_at  BIGINT
);

CREATE INDEX agent_tokens_user ON agent_tokens(user_id);

CREATE INDEX identities_email ON identities(email) WHERE email IS NOT NULL;

CREATE TABLE native_recordings (
    id              TEXT COLLATE "C" PRIMARY KEY,
    source_id       TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    channel_item    TEXT COLLATE "C" NOT NULL,
    start           BIGINT NOT NULL,
    stop            BIGINT NOT NULL,
    state           TEXT COLLATE "C" NOT NULL,
    title           TEXT COLLATE "C" NOT NULL DEFAULT '',
    subtitle        TEXT COLLATE "C" NOT NULL DEFAULT '',
    description     TEXT COLLATE "C" NOT NULL DEFAULT '',
    epg_id          TEXT COLLATE "C" NOT NULL DEFAULT '',
    programme_start BIGINT NOT NULL DEFAULT 0,
    -- What has been uploaded: the segments' bytes and length.
    bytes           BIGINT NOT NULL DEFAULT 0,
    duration_ms     BIGINT NOT NULL DEFAULT 0,
    -- FFmpeg runs so far; each after the first follows a break in the
    -- stream and starts with a discontinuity.
    runs            BIGINT NOT NULL DEFAULT 0,
    error           TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL
);

CREATE INDEX native_recordings_source ON native_recordings(source_id);

CREATE INDEX native_recordings_due ON native_recordings(state, start);

CREATE TABLE native_segments (
    recording_id  TEXT COLLATE "C" NOT NULL REFERENCES native_recordings(id) ON DELETE CASCADE,
    seq           BIGINT NOT NULL,
    name          TEXT COLLATE "C" NOT NULL,
    duration_ms   BIGINT NOT NULL,
    bytes         BIGINT NOT NULL,
    discontinuity BIGINT NOT NULL DEFAULT 0 CHECK (discontinuity IN (0, 1)),
    PRIMARY KEY (recording_id, seq)
);

CREATE TABLE catalog_channel_src (
    source_id    TEXT COLLATE "C" NOT NULL,
    view_key     TEXT COLLATE "C" NOT NULL,
    item_id      TEXT COLLATE "C" NOT NULL,
    title        TEXT COLLATE "C" NOT NULL,
    number       DOUBLE PRECISION NOT NULL DEFAULT 0,
    category     TEXT COLLATE "C" NOT NULL DEFAULT '',
    image        TEXT COLLATE "C" NOT NULL DEFAULT '',
    epg_id       TEXT COLLATE "C" NOT NULL DEFAULT '',
    catchup_days BIGINT NOT NULL DEFAULT 0,
    remote       BIGINT NOT NULL DEFAULT 0,
    added        BIGINT NOT NULL DEFAULT 0,
    -- The rest of what the source sent, carried to the catalog row as is.
    year         BIGINT NOT NULL DEFAULT 0,
    rating       DOUBLE PRECISION NOT NULL DEFAULT 0,
    genres       TEXT COLLATE "C" NOT NULL DEFAULT '[]',
    parent_id    TEXT COLLATE "C" NOT NULL DEFAULT '',
    tmdb         TEXT COLLATE "C" NOT NULL DEFAULT '',
    imdb         TEXT COLLATE "C" NOT NULL DEFAULT '',
    tvdb         TEXT COLLATE "C" NOT NULL DEFAULT '',
    ratings      TEXT COLLATE "C" NOT NULL DEFAULT '',
    PRIMARY KEY (source_id, view_key, item_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
);

CREATE TABLE catalog_channel_groups (
    source_id   TEXT COLLATE "C" NOT NULL,
    view_key    TEXT COLLATE "C" NOT NULL,
    category_id TEXT COLLATE "C" NOT NULL,
    name        TEXT COLLATE "C" NOT NULL,
    position    BIGINT NOT NULL,
    PRIMARY KEY (source_id, view_key, category_id),
    FOREIGN KEY (source_id, view_key) REFERENCES catalog_views (source_id, view_key) ON DELETE CASCADE
);

CREATE TABLE channel_groups (
    id          TEXT COLLATE "C" PRIMARY KEY,
    kind        TEXT COLLATE "C" NOT NULL DEFAULT 'group' CHECK (kind IN ('group', 'list')),
    name        TEXT COLLATE "C" NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 100),
    position    BIGINT NOT NULL,
    number_from DOUBLE PRECISION CHECK (number_from >= 0),
    version     BIGINT NOT NULL DEFAULT 1,
    created_at  BIGINT NOT NULL
);

CREATE TABLE channel_list_items (
    list_id   TEXT COLLATE "C" NOT NULL REFERENCES channel_groups(id) ON DELETE CASCADE,
    source_id TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id   TEXT COLLATE "C" NOT NULL,
    position  BIGINT NOT NULL,
    name      TEXT COLLATE "C" CHECK (length(name) BETWEEN 1 AND 200), -- NULL: the channel's own
    PRIMARY KEY (list_id, source_id, item_id)
);

CREATE INDEX channel_list_items_order ON channel_list_items (list_id, position);

CREATE TABLE guide_sources (
    id          TEXT COLLATE "C" PRIMARY KEY,
    name        TEXT COLLATE "C" NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    position    BIGINT NOT NULL,
    source_id   TEXT COLLATE "C" UNIQUE REFERENCES sources(id) ON DELETE CASCADE,
    url         TEXT COLLATE "C",               -- secrets in it never leave the server
    allow_hosts TEXT COLLATE "C" NOT NULL DEFAULT '[]' CHECK (allow_hosts IS JSON),
    refresh_min BIGINT NOT NULL DEFAULT 360 CHECK (refresh_min BETWEEN 15 AND 10080),
    offset_min  BIGINT NOT NULL DEFAULT 0 CHECK (offset_min BETWEEN -720 AND 720),
    enabled     BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version     BIGINT NOT NULL DEFAULT 1,
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL,
    CHECK ((source_id IS NULL) <> (url IS NULL))
);

CREATE TABLE channel_edits (
    source_id     TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id       TEXT COLLATE "C" NOT NULL,
    name          TEXT COLLATE "C" CHECK (length(name) BETWEEN 1 AND 200),
    number        DOUBLE PRECISION CHECK (number >= 0),
    group_id      TEXT COLLATE "C" REFERENCES channel_groups(id) ON DELETE SET NULL,
    image         TEXT COLLATE "C",
    hidden        BIGINT CHECK (hidden IN (0, 1)),
    guide_mode    TEXT COLLATE "C" CHECK (guide_mode IN ('auto', 'own', 'manual', 'none')),
    guide_id      TEXT COLLATE "C" REFERENCES guide_sources(id) ON DELETE SET NULL,
    guide_channel TEXT COLLATE "C",
    offset_min    BIGINT CHECK (offset_min BETWEEN -720 AND 720),
    placeholder   BIGINT CHECK (placeholder IN (0, 30, 60, 120, 180)),
    -- What the channel looked like when edited, to offer moving the edit
    -- to a channel that replaced it.
    seen_title    TEXT COLLATE "C" NOT NULL DEFAULT '',
    seen_category TEXT COLLATE "C" NOT NULL DEFAULT '',
    seen_epg_id   TEXT COLLATE "C" NOT NULL DEFAULT '',
    lost_at       BIGINT,          -- gone from an enabled source
    version       BIGINT NOT NULL DEFAULT 1,
    updated_at    BIGINT NOT NULL,
    updated_by    TEXT COLLATE "C" REFERENCES users(id) ON DELETE SET NULL,
    PRIMARY KEY (source_id, item_id)
);

CREATE TABLE channel_rules (
    id         TEXT COLLATE "C" PRIMARY KEY,
    position   BIGINT NOT NULL,
    enabled    BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    match      TEXT COLLATE "C" NOT NULL CHECK (match IS JSON),
    action     TEXT COLLATE "C" NOT NULL CHECK (action IS JSON),
    version    BIGINT NOT NULL DEFAULT 1,
    updated_at BIGINT NOT NULL
);

CREATE TABLE channel_name_strip (
    id        TEXT COLLATE "C" PRIMARY KEY,
    position  BIGINT NOT NULL,
    enabled   BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    source_id TEXT COLLATE "C" REFERENCES sources(id) ON DELETE CASCADE, -- NULL: every source
    text      TEXT COLLATE "C" NOT NULL CHECK (length(text) BETWEEN 1 AND 100),
    place     TEXT COLLATE "C" NOT NULL CHECK (place IN ('prefix', 'suffix', 'anywhere')),
    version   BIGINT NOT NULL DEFAULT 1
);

CREATE TABLE channel_source_defaults (
    source_id   TEXT COLLATE "C" PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
    unmatched   TEXT COLLATE "C" NOT NULL DEFAULT 'shown' CHECK (unmatched IN ('shown', 'hidden')),
    hold_new    BIGINT NOT NULL DEFAULT 0 CHECK (hold_new IN (0, 1)),
    -- Whose logo wins: the source's, a matched guide's, or a guide's only
    -- where the source sends none.
    logos       TEXT COLLATE "C" NOT NULL DEFAULT 'source' CHECK (logos IN ('source', 'guide', 'guide_if_missing')),
    -- Minutes between index runs; NULL is the server's default.
    index_min   BIGINT CHECK (index_min BETWEEN 15 AND 10080),
    version     BIGINT NOT NULL DEFAULT 1
);

CREATE TABLE channel_review (
    source_id   TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id     TEXT COLLATE "C" NOT NULL,
    first_seen  BIGINT NOT NULL,
    reviewed_at BIGINT,            -- NULL: waiting (and hidden, if the source holds new channels)
    PRIMARY KEY (source_id, item_id)
);

CREATE TABLE guide_channels (
    guide_id   TEXT COLLATE "C" NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id TEXT COLLATE "C" NOT NULL,
    names      TEXT COLLATE "C" NOT NULL DEFAULT '[]' CHECK (names IS JSON),
    norm_name  TEXT COLLATE "C" NOT NULL DEFAULT '',
    lcn        TEXT COLLATE "C" NOT NULL DEFAULT '',
    icon       TEXT COLLATE "C" NOT NULL DEFAULT '',
    programs   BIGINT NOT NULL DEFAULT 0,
    last_stop  BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (guide_id, channel_id)
);

CREATE INDEX guide_channels_name ON guide_channels (guide_id, norm_name);

CREATE INDEX guide_channels_lcn  ON guide_channels (guide_id, lcn) WHERE lcn <> '';

CREATE TABLE guide_runs (
    id         BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    guide_id TEXT COLLATE "C" NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    started  BIGINT NOT NULL,
    finished BIGINT NOT NULL,
    error    TEXT COLLATE "C" NOT NULL DEFAULT '',
    bytes    BIGINT NOT NULL DEFAULT 0,
    programs BIGINT NOT NULL DEFAULT 0,
    channels BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX guide_runs_guide ON guide_runs (guide_id, id);

CREATE TABLE channel_guides (
    source_id  TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT COLLATE "C" NOT NULL,
    guide_id   TEXT COLLATE "C" REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id TEXT COLLATE "C" NOT NULL DEFAULT '',
    method     TEXT COLLATE "C" NOT NULL CHECK (method IN ('guide_id', 'name', 'number', 'fuzzy', 'manual')),
    score      BIGINT NOT NULL DEFAULT 100,
    PRIMARY KEY (source_id, item_id)
);

CREATE TABLE guide_suggestions (
    source_id  TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT COLLATE "C" NOT NULL,
    guide_id   TEXT COLLATE "C" NOT NULL REFERENCES guide_sources(id) ON DELETE CASCADE,
    channel_id TEXT COLLATE "C" NOT NULL,
    score      BIGINT NOT NULL CHECK (score BETWEEN 0 AND 100),
    PRIMARY KEY (source_id, item_id)
);

CREATE TABLE program_fixes (
    id       TEXT COLLATE "C" PRIMARY KEY,
    position BIGINT NOT NULL,
    enabled  BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    guide_id TEXT COLLATE "C" REFERENCES guide_sources(id) ON DELETE CASCADE, -- NULL: every guide
    field    TEXT COLLATE "C" NOT NULL CHECK (field IN ('title', 'description', 'both')),
    find     TEXT COLLATE "C" NOT NULL CHECK (length(find) BETWEEN 1 AND 500),
    replace  TEXT COLLATE "C" NOT NULL DEFAULT '' CHECK (length(replace) <= 500),
    regex    BIGINT NOT NULL DEFAULT 0 CHECK (regex IN (0, 1)),
    version  BIGINT NOT NULL DEFAULT 1
);

CREATE TABLE channel_backups (
    source_id        TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id          TEXT COLLATE "C" NOT NULL,
    position         BIGINT NOT NULL,
    backup_source_id TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    backup_item_id   TEXT COLLATE "C" NOT NULL,
    PRIMARY KEY (source_id, item_id, backup_source_id, backup_item_id)
);

CREATE TABLE catalog_fts (
    id  BIGINT PRIMARY KEY REFERENCES catalog_items(id) ON DELETE CASCADE,
    tsv tsvector NOT NULL
);

CREATE INDEX catalog_fts_tsv ON catalog_fts USING gin (tsv);

CREATE FUNCTION catalog_items_fts() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO catalog_fts (id, tsv) VALUES (NEW.id, reeltinee_fts(NEW.title))
        ON CONFLICT (id) DO UPDATE SET tsv = excluded.tsv;
    RETURN NULL;
END
$$;

CREATE TRIGGER catalog_items_fts_insert AFTER INSERT OR UPDATE OF title ON catalog_items
    FOR EACH ROW EXECUTE FUNCTION catalog_items_fts();
