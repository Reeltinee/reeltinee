-- reeltinee: contract
--
-- Nested profiles, step one (server/docs/profiles.md): households, their
-- profiles and the logins that belong to them. Every user becomes its own
-- household with one profile, its default; both take the user's id, so
-- every id already stored keeps pointing at the same person. The per-person
-- tables move from the user to the profile (user_id becomes profile_id,
-- referencing profiles), and the PIN moves onto the profile. Recordings and
-- series rules keep the user who scheduled them and gain the household and
-- the profile. Not additive: an older server refuses this database, and
-- rolling back is restoring the backup taken before the upgrade.

CREATE TABLE households (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

-- kids_limits is a kids profile's limits as JSON ({max_age, allow_unrated,
-- live_categories}); NULL on a grown-up. pin_hash is hashed like a
-- password; NULL without a PIN.
CREATE TABLE profiles (
    id           TEXT PRIMARY KEY,
    household_id TEXT NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL DEFAULT 'grown_up' CHECK (kind IN ('grown_up', 'kids')),
    avatar       TEXT,
    color        TEXT NOT NULL DEFAULT 'gray',
    pin_hash     TEXT,
    pin_updated_at INTEGER,
    kids_limits  TEXT CHECK (kids_limits IS NULL OR json_valid(kids_limits)),
    created_at   INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (household_id, id)
) STRICT;
CREATE INDEX profiles_household ON profiles(household_id, created_at);

-- A login's household and the profile its new sessions start on, which
-- must be one of that household's.
CREATE TABLE household_logins (
    user_id            TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    household_id       TEXT NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    default_profile_id TEXT NOT NULL,
    joined_at          INTEGER NOT NULL DEFAULT (unixepoch()),
    FOREIGN KEY (household_id, default_profile_id) REFERENCES profiles(household_id, id)
) STRICT;
CREATE INDEX household_logins_household ON household_logins(household_id);

INSERT INTO households (id, name, created_at)
    SELECT id, CASE WHEN display_name <> '' THEN display_name ELSE username END, created_at FROM users;
INSERT INTO profiles (id, household_id, name, pin_hash, pin_updated_at, created_at)
    SELECT u.id, u.id, CASE WHEN u.display_name <> '' THEN u.display_name ELSE u.username END,
        p.hash, p.updated_at, u.created_at
    FROM users u LEFT JOIN user_pins p ON p.user_id = u.id;
INSERT INTO household_logins (user_id, household_id, default_profile_id, joined_at)
    SELECT id, id, id, created_at FROM users;

-- Removing a household's last login removes the household, its profiles
-- and their data, as removing a user did before. (A new login's household
-- and profile are made with it, in Go: store.AddLoginHousehold.)
CREATE TRIGGER household_logins_last AFTER DELETE ON household_logins
WHEN NOT EXISTS (SELECT 1 FROM household_logins WHERE household_id = OLD.household_id) BEGIN
    DELETE FROM households WHERE id = OLD.household_id;
END;

DROP TABLE user_pins;

-- The session's active profile; NULL means its login's default.
ALTER TABLE sessions ADD COLUMN active_profile_id TEXT REFERENCES profiles(id) ON DELETE CASCADE;

ALTER TABLE recordings ADD COLUMN household_id TEXT REFERENCES households(id) ON DELETE SET NULL;
ALTER TABLE recordings ADD COLUMN profile_id TEXT REFERENCES profiles(id) ON DELETE SET NULL;
UPDATE recordings SET household_id = user_id, profile_id = user_id WHERE user_id IS NOT NULL;
CREATE INDEX recordings_household ON recordings(household_id);
ALTER TABLE recording_series ADD COLUMN household_id TEXT REFERENCES households(id) ON DELETE SET NULL;
ALTER TABLE recording_series ADD COLUMN profile_id TEXT REFERENCES profiles(id) ON DELETE SET NULL;
UPDATE recording_series SET household_id = user_id, profile_id = user_id WHERE user_id IS NOT NULL;

-- The per-person tables, rebuilt keyed by profile. None has a table that
-- references it, so dropping the old copy cascades nowhere. A row whose
-- user is gone (none, with foreign keys on) is left behind.
CREATE TABLE watch_state_new (
    profile_id  TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    source_id   TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id     TEXT NOT NULL,
    position_ms INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    played      INTEGER NOT NULL DEFAULT 0 CHECK (played IN (0, 1)),
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (profile_id, source_id, item_id)
) STRICT;
INSERT INTO watch_state_new SELECT user_id, source_id, item_id, position_ms, duration_ms, played, updated_at FROM watch_state WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE watch_state;
ALTER TABLE watch_state_new RENAME TO watch_state;
CREATE INDEX watch_state_continue ON watch_state(profile_id, updated_at DESC);

CREATE TABLE favorites_new (
    profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (profile_id, source_id, item_id)
) STRICT;
INSERT INTO favorites_new SELECT user_id, source_id, item_id, created_at FROM favorites WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE favorites;
ALTER TABLE favorites_new RENAME TO favorites;

CREATE TABLE live_views_new (
    profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT NOT NULL,
    count      INTEGER NOT NULL DEFAULT 0 CHECK (count >= 0),
    last_at    INTEGER NOT NULL,
    PRIMARY KEY (profile_id, source_id, item_id)
) STRICT;
INSERT INTO live_views_new SELECT user_id, source_id, item_id, count, last_at FROM live_views WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE live_views;
ALTER TABLE live_views_new RENAME TO live_views;

CREATE TABLE user_preferences_new (
    profile_id TEXT PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    value      TEXT NOT NULL CHECK (json_valid(value)),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
INSERT INTO user_preferences_new SELECT user_id, value, updated_at FROM user_preferences WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE user_preferences;
ALTER TABLE user_preferences_new RENAME TO user_preferences;

CREATE TABLE downloads_new (
    id           TEXT PRIMARY KEY,
    profile_id   TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    item_ref     TEXT NOT NULL,
    source_id    TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    title        TEXT NOT NULL DEFAULT '',
    series_title TEXT NOT NULL DEFAULT '',
    series_id    TEXT NOT NULL DEFAULT '',
    season       INTEGER NOT NULL DEFAULT 0,
    episode      INTEGER NOT NULL DEFAULT 0,
    height       INTEGER NOT NULL,
    state        TEXT NOT NULL,
    progress     REAL NOT NULL DEFAULT 0,
    error        TEXT NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    duration_ms  INTEGER NOT NULL DEFAULT 0,
    bytes        INTEGER NOT NULL DEFAULT 0,
    playlist     TEXT NOT NULL DEFAULT '',
    files_prefix TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    ready_at     INTEGER,
    expires_at   INTEGER NOT NULL,
    -- The login that asked: its source access and accounts make the copy.
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    UNIQUE (profile_id, item_ref)
) STRICT;
INSERT INTO downloads_new SELECT id, user_id, item_ref, source_id, kind, title, series_title, series_id, season, episode,
    height, state, progress, error, attempts, duration_ms, bytes, playlist, files_prefix, created_at, updated_at,
    ready_at, expires_at, user_id FROM downloads WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE downloads;
ALTER TABLE downloads_new RENAME TO downloads;
CREATE INDEX downloads_state ON downloads (state, created_at);
CREATE INDEX downloads_expires ON downloads (expires_at);
CREATE INDEX downloads_source ON downloads (source_id);
CREATE INDEX downloads_user ON downloads (user_id);

CREATE TABLE notifications_new (
    id           TEXT PRIMARY KEY,
    profile_id   TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    dedup        TEXT NOT NULL,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    ref          TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    seen_at      INTEGER,
    dismissed_at INTEGER,
    pushed_at    INTEGER,
    UNIQUE (profile_id, dedup)
) STRICT;
INSERT INTO notifications_new SELECT id, user_id, kind, dedup, title, body, ref, created_at, seen_at, dismissed_at, pushed_at
    FROM notifications WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE notifications;
ALTER TABLE notifications_new RENAME TO notifications;
CREATE INDEX notifications_profile ON notifications(profile_id, created_at);

CREATE TABLE keep_requests_new (
    profile_id   TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    tmdb         INTEGER NOT NULL,
    title        TEXT NOT NULL DEFAULT '',
    requested_at INTEGER NOT NULL,
    checked_at   INTEGER NOT NULL DEFAULT 0,
    -- When Seerr first said it's available; ready_at when the member was told.
    available_at INTEGER,
    ready_at     INTEGER,
    -- The login that asked, whose Seerr identity the request goes under.
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (profile_id, kind, tmdb)
) STRICT;
INSERT INTO keep_requests_new SELECT user_id, kind, tmdb, title, requested_at, checked_at, available_at, ready_at,
    user_id FROM keep_requests WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE keep_requests;
ALTER TABLE keep_requests_new RENAME TO keep_requests;

CREATE TABLE notify_follows_new (
    profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    series_ref TEXT NOT NULL,
    newest_at  INTEGER NOT NULL,
    checked_at INTEGER NOT NULL,
    PRIMARY KEY (profile_id, series_ref)
) STRICT;
INSERT INTO notify_follows_new SELECT user_id, series_ref, newest_at, checked_at FROM notify_follows WHERE user_id IN (SELECT id FROM profiles);
DROP TABLE notify_follows;
ALTER TABLE notify_follows_new RENAME TO notify_follows;
