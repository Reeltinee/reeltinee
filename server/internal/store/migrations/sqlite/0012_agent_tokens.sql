-- Agent tokens (see internal/agentapi). Each token is bound to one user and
-- acts as them through the agent API: it sees and records only what that
-- user may. Only the SHA-256 of a token is kept. source is 'env' for tokens
-- the environment provisions (KLIEG_AGENT_TOKEN_<NAME>), revoked once they
-- leave it, and 'app' for those an admin made. Times are Unix seconds.
CREATE TABLE agent_tokens (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    hash        BLOB NOT NULL UNIQUE,
    can_record  INTEGER NOT NULL DEFAULT 1 CHECK (can_record IN (0, 1)),
    per_minute  INTEGER NOT NULL DEFAULT 60 CHECK (per_minute BETWEEN 1 AND 600),
    source      TEXT NOT NULL CHECK (source IN ('env', 'app')),
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  INTEGER NOT NULL,
    used_at     INTEGER,
    revoked_at  INTEGER
) STRICT;

CREATE INDEX agent_tokens_user ON agent_tokens(user_id);
