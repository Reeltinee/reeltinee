-- reeltinee: additive
--
-- Nested profiles, switching and kids (migrations/sqlite/0028_profile_switching.sql).
ALTER TABLE sessions ADD COLUMN device_grant TEXT COLLATE "C" CHECK (device_grant IS NULL OR device_grant IN ('household', 'kids'));
ALTER TABLE sessions ADD COLUMN lineage_id TEXT COLLATE "C";

ALTER TABLE pairings ADD COLUMN device_grant TEXT COLLATE "C" CHECK (device_grant IS NULL OR device_grant IN ('household', 'kids'));
ALTER TABLE pairings ADD COLUMN profile_id TEXT COLLATE "C" REFERENCES profiles(id) ON DELETE SET NULL;

ALTER TABLE push_devices ADD COLUMN profile_id TEXT COLLATE "C" REFERENCES profiles(id) ON DELETE SET NULL;
ALTER TABLE push_devices ADD COLUMN session_id TEXT COLLATE "C";
CREATE INDEX push_devices_session ON push_devices(session_id);

ALTER TABLE households ADD COLUMN sources TEXT COLLATE "C";
