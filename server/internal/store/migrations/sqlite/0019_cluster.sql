-- reeltinee: additive
--
-- What servers sharing a Postgres database coordinate through.
-- SQLite runs one server and leaves both tables empty; they exist so both
-- backends keep the same schema version.
--
-- cluster_plays: each server's play tickets, plays starting and live
-- sessions per source, so the stream, per-user and tuner limits count every
-- server's. A server rewrites its rows every few seconds (seen_at); rows a
-- server stopped refreshing no longer count. ended is set by another server
-- that put the ticket over its user's limit; the holder ends it.
-- started_at is in milliseconds (the writing server's clock, ordering a
-- user's tickets); seen_at in seconds (the database's clock, unixepoch()).
CREATE TABLE cluster_plays (
    instance   TEXT NOT NULL,
    id         TEXT NOT NULL,
    kind       TEXT NOT NULL,
    user_id    TEXT NOT NULL DEFAULT '',
    run        TEXT NOT NULL DEFAULT '',
    grp        TEXT NOT NULL DEFAULT '',
    n          INTEGER NOT NULL DEFAULT 1,
    started_at INTEGER NOT NULL DEFAULT 0,
    seen_at    INTEGER NOT NULL,
    ended      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (instance, id)
) STRICT;
CREATE INDEX cluster_plays_seen ON cluster_plays (seen_at);

-- rate_limits: the sign-in and pairing token buckets, keyed by a hash of
-- the username or address, so every server spends from the same bucket.
CREATE TABLE rate_limits (
    bucket TEXT NOT NULL,
    key    TEXT NOT NULL,
    tokens REAL NOT NULL,
    at_ms  INTEGER NOT NULL,
    PRIMARY KEY (bucket, key)
) STRICT;
CREATE INDEX rate_limits_at ON rate_limits (at_ms);
