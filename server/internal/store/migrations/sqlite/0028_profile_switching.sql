-- reeltinee: additive
--
-- Nested profiles, switching and kids (server/docs/profiles.md), on top of
-- 0027's households and profiles. Every column is new and nullable, so an
-- older server that knows 0027 still runs against this schema.
--
-- sessions.device_grant: a paired TV's grant, "household" (any of the
-- household's profiles) or "kids" (its kids profiles only); NULL for a
-- password, Pocket ID or browser sign-in. sessions.lineage_id: the first
-- session of the chain a profile switch replaces, so wrong PIN guesses
-- stay counted across switches; NULL means the session's own id.
ALTER TABLE sessions ADD COLUMN device_grant TEXT CHECK (device_grant IS NULL OR device_grant IN ('household', 'kids'));
ALTER TABLE sessions ADD COLUMN lineage_id TEXT;

-- What an approver chose for a pending TV: the grant, and for a kids grant
-- the kids profile it starts on (NULL: the household's oldest).
ALTER TABLE pairings ADD COLUMN device_grant TEXT CHECK (device_grant IS NULL OR device_grant IN ('household', 'kids'));
ALTER TABLE pairings ADD COLUMN profile_id TEXT REFERENCES profiles(id) ON DELETE SET NULL;

-- A device's push registration follows its session's active profile:
-- profile_id NULL means the login's default profile, session_id the
-- session that registered it (moved along by a switch).
ALTER TABLE push_devices ADD COLUMN profile_id TEXT REFERENCES profiles(id) ON DELETE SET NULL;
ALTER TABLE push_devices ADD COLUMN session_id TEXT;
CREATE INDEX push_devices_session ON push_devices(session_id);

-- The server owner's optional narrowing of the server's sources for one
-- household: a JSON list of source ids, NULL for every source.
ALTER TABLE households ADD COLUMN sources TEXT CHECK (sources IS NULL OR json_valid(sources));
