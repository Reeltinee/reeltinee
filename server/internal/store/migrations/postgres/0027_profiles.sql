-- reeltinee: contract
--
-- Nested profiles, step one (server/docs/profiles.md); the SQLite
-- migration of the same number explains it. Every user becomes its own
-- household with one profile, both taking the user's id; the per-person
-- tables' user_id becomes profile_id, referencing profiles; the PIN moves
-- onto the profile. Not additive: an older server refuses this database.

CREATE TABLE households (
    id         TEXT COLLATE "C" PRIMARY KEY,
    name       TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL DEFAULT unixepoch()
);

CREATE TABLE profiles (
    id             TEXT COLLATE "C" PRIMARY KEY,
    household_id   TEXT COLLATE "C" NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    name           TEXT COLLATE "C" NOT NULL,
    kind           TEXT COLLATE "C" NOT NULL DEFAULT 'grown_up' CHECK (kind IN ('grown_up', 'kids')),
    avatar         TEXT COLLATE "C",
    color          TEXT COLLATE "C" NOT NULL DEFAULT 'gray',
    pin_hash       TEXT COLLATE "C",
    pin_updated_at BIGINT,
    kids_limits    TEXT COLLATE "C" CHECK (kids_limits IS NULL OR kids_limits IS JSON),
    created_at     BIGINT NOT NULL DEFAULT unixepoch(),
    UNIQUE (household_id, id)
);
CREATE INDEX profiles_household ON profiles(household_id, created_at);

CREATE TABLE household_logins (
    user_id            TEXT COLLATE "C" PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    household_id       TEXT COLLATE "C" NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    default_profile_id TEXT COLLATE "C" NOT NULL,
    joined_at          BIGINT NOT NULL DEFAULT unixepoch(),
    FOREIGN KEY (household_id, default_profile_id) REFERENCES profiles(household_id, id)
);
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
CREATE FUNCTION household_logins_last() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM household_logins WHERE household_id = OLD.household_id) THEN
        DELETE FROM households WHERE id = OLD.household_id;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER household_logins_last AFTER DELETE ON household_logins FOR EACH ROW EXECUTE FUNCTION household_logins_last();

DROP TABLE user_pins;

ALTER TABLE sessions ADD COLUMN active_profile_id TEXT COLLATE "C" REFERENCES profiles(id) ON DELETE CASCADE;

ALTER TABLE recordings ADD COLUMN household_id TEXT COLLATE "C" REFERENCES households(id) ON DELETE SET NULL;
ALTER TABLE recordings ADD COLUMN profile_id TEXT COLLATE "C" REFERENCES profiles(id) ON DELETE SET NULL;
UPDATE recordings SET household_id = user_id, profile_id = user_id WHERE user_id IS NOT NULL;
CREATE INDEX recordings_household ON recordings(household_id);
ALTER TABLE recording_series ADD COLUMN household_id TEXT COLLATE "C" REFERENCES households(id) ON DELETE SET NULL;
ALTER TABLE recording_series ADD COLUMN profile_id TEXT COLLATE "C" REFERENCES profiles(id) ON DELETE SET NULL;
UPDATE recording_series SET household_id = user_id, profile_id = user_id WHERE user_id IS NOT NULL;

-- The per-person tables: rename the column and point it at profiles.
DO $$
DECLARE
    t TEXT;
    c TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['watch_state', 'favorites', 'live_views', 'user_preferences', 'downloads',
            'notifications', 'keep_requests', 'notify_follows'] LOOP
        FOR c IN SELECT con.conname FROM pg_constraint con
                JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = ANY (con.conkey)
                WHERE con.conrelid = t::regclass AND con.contype = 'f' AND a.attname = 'user_id' LOOP
            EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', t, c);
        END LOOP;
        EXECUTE format('ALTER TABLE %I RENAME COLUMN user_id TO profile_id', t);
        EXECUTE format('DELETE FROM %I WHERE profile_id NOT IN (SELECT id FROM profiles)', t);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I FOREIGN KEY (profile_id) REFERENCES profiles(id) ON DELETE CASCADE',
            t, t || '_profile_id_fkey');
    END LOOP;
END $$;

ALTER INDEX notifications_user RENAME TO notifications_profile;

-- Downloads and Keep requests also keep the login that asked: its source
-- access and accounts make the copy, its Seerr identity makes the request.
ALTER TABLE downloads ADD COLUMN user_id TEXT COLLATE "C" REFERENCES users(id) ON DELETE CASCADE;
UPDATE downloads SET user_id = profile_id;
ALTER TABLE downloads ALTER COLUMN user_id SET NOT NULL;
CREATE INDEX downloads_user ON downloads (user_id);
ALTER TABLE keep_requests ADD COLUMN user_id TEXT COLLATE "C" REFERENCES users(id) ON DELETE CASCADE;
UPDATE keep_requests SET user_id = profile_id;
ALTER TABLE keep_requests ALTER COLUMN user_id SET NOT NULL;
