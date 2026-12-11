-- reeltinee: additive
--
-- cluster_lease: the leading server's term (store.Term). Each server that
-- takes the leader lock adds one to generation before it starts any work;
-- a leader's writes that must not outlive its lead (the recorder's) check
-- the generation they began with, holding this row shared, so a server
-- that lost the lock without noticing yet can't write after a takeover.
-- One row (id 1).
CREATE TABLE cluster_lease (
    id         BIGINT PRIMARY KEY,
    generation BIGINT NOT NULL,
    instance   TEXT COLLATE "C" NOT NULL DEFAULT '',
    taken_at   BIGINT NOT NULL DEFAULT 0
);

-- cluster_plays.info: a ticket row's play as the admin's sessions list
-- shows it (JSON, rewritten with the row), so every server can list and
-- stop every server's plays, and the quiet-ticket yield sees how long the
-- ticket has been idle.
ALTER TABLE cluster_plays ADD COLUMN info TEXT NOT NULL DEFAULT '';
