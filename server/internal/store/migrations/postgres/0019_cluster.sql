-- reeltinee: additive
--
-- What servers sharing a Postgres database coordinate through.
-- SQLite (migrations/sqlite) runs one server and leaves both tables empty.
--
-- cluster_plays: each server's play tickets, plays starting and live
-- sessions per source, so the stream, per-user and tuner limits count every
-- server's. A server rewrites its rows every few seconds (seen_at); rows a
-- server stopped refreshing no longer count. ended is set by another server
-- that put the ticket over its user's limit; the holder ends it.
-- started_at is in milliseconds (the writing server's clock, ordering a
-- user's tickets); seen_at in seconds (the database's clock, unixepoch()).
CREATE TABLE cluster_plays (
    instance   TEXT COLLATE "C" NOT NULL,
    id         TEXT COLLATE "C" NOT NULL,
    kind       TEXT COLLATE "C" NOT NULL,
    user_id    TEXT COLLATE "C" NOT NULL DEFAULT '',
    run        TEXT COLLATE "C" NOT NULL DEFAULT '',
    grp        TEXT COLLATE "C" NOT NULL DEFAULT '',
    n          BIGINT NOT NULL DEFAULT 1,
    started_at BIGINT NOT NULL DEFAULT 0,
    seen_at    BIGINT NOT NULL,
    ended      TEXT COLLATE "C" NOT NULL DEFAULT '',
    PRIMARY KEY (instance, id)
);
CREATE INDEX cluster_plays_seen ON cluster_plays (seen_at);

-- rate_limits: the sign-in and pairing token buckets, keyed by a hash of
-- the username or address, so every server spends from the same bucket.
CREATE TABLE rate_limits (
    bucket TEXT COLLATE "C" NOT NULL,
    key    TEXT COLLATE "C" NOT NULL,
    tokens DOUBLE PRECISION NOT NULL,
    at_ms  BIGINT NOT NULL,
    PRIMARY KEY (bucket, key)
);
CREATE INDEX rate_limits_at ON rate_limits (at_ms);
