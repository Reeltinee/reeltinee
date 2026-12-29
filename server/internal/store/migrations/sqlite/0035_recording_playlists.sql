-- reeltinee: additive
ALTER TABLE native_recordings ADD COLUMN final_pending INTEGER NOT NULL DEFAULT 0;
CREATE INDEX native_final_pending ON native_recordings(id) WHERE final_pending = 1;
