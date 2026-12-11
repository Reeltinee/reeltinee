-- reeltinee: additive
--
-- A person's optional 4-digit PIN for "Who's watching?" on a shared TV
-- (migrations/sqlite/0021_user_pins.sql).
CREATE TABLE user_pins (
    user_id    TEXT COLLATE "C" PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    hash       TEXT COLLATE "C" NOT NULL,
    updated_at BIGINT NOT NULL DEFAULT unixepoch()
);
