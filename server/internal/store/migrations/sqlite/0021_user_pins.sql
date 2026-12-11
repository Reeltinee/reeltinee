-- reeltinee: additive
--
-- A person's optional 4-digit PIN for "Who's watching?" on a shared TV:
-- a TV that holds several people's sessions asks for it before switching
-- to them. Hashed like a password; one row per user who set one.
CREATE TABLE user_pins (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    hash       TEXT NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
