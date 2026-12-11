-- reeltinee: additive
--
-- What servers sharing a Postgres database coordinate through (see
-- migrations/postgres); SQLite runs one server and leaves these empty, so
-- both backends keep the same schema version.
--
-- cluster_lease: the leading server's term (store.Term).
CREATE TABLE cluster_lease (
    id         INTEGER PRIMARY KEY,
    generation INTEGER NOT NULL,
    instance   TEXT NOT NULL DEFAULT '',
    taken_at   INTEGER NOT NULL DEFAULT 0
) STRICT;

-- cluster_plays.info: a ticket row's play as the admin's sessions list
-- shows it (JSON).
ALTER TABLE cluster_plays ADD COLUMN info TEXT NOT NULL DEFAULT '';
