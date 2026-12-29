-- reeltinee: additive
--
-- What the "Describe it" assistant (internal/assistant) has spent on the
-- Anthropic API, one row per UTC calendar month ('2026-12'), so the monthly
-- cap holds across restarts and across the servers sharing a database.
-- Amounts are in billionths of a US dollar. spent_nano is what responses'
-- usage cost; held_nano is set aside for calls under way, each at its worst
-- case, and given back (or turned into spent_nano) when the call returns.
-- updated_at is when either last changed (Unix seconds): holds a crashed
-- server left are dropped once nothing has changed for a while. The token
-- counts are for the admin's Server page.
CREATE TABLE assistant_spend (
    month              TEXT PRIMARY KEY,
    spent_nano         INTEGER NOT NULL DEFAULT 0,
    held_nano          INTEGER NOT NULL DEFAULT 0,
    calls              INTEGER NOT NULL DEFAULT 0,
    input_tokens       INTEGER NOT NULL DEFAULT 0,
    output_tokens      INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    updated_at         INTEGER NOT NULL DEFAULT 0
);
