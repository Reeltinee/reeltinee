-- reeltinee: additive
--
-- Records which migrations only add things an older server ignores, so a
-- server can start on a database that a newer one migrated, as after a
-- rollback. Migration 17 ran before the column existed; it was additive.

ALTER TABLE schema_migrations ADD COLUMN additive INTEGER NOT NULL DEFAULT 0;
UPDATE schema_migrations SET additive = 1 WHERE version = 17;
