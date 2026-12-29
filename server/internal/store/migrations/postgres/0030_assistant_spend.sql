-- reeltinee: additive
--
-- The "Describe it" assistant's spending (migrations/sqlite/0030_assistant_spend.sql).
CREATE TABLE assistant_spend (
    month              TEXT COLLATE "C" PRIMARY KEY,
    spent_nano         BIGINT NOT NULL DEFAULT 0,
    held_nano          BIGINT NOT NULL DEFAULT 0,
    calls              BIGINT NOT NULL DEFAULT 0,
    input_tokens       BIGINT NOT NULL DEFAULT 0,
    output_tokens      BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens  BIGINT NOT NULL DEFAULT 0,
    cache_write_tokens BIGINT NOT NULL DEFAULT 0,
    updated_at         BIGINT NOT NULL DEFAULT 0
);
