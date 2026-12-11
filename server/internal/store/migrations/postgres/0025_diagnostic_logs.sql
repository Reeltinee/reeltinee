-- reeltinee: additive
--
-- Logs a member's app sent (api/diagnostics.go); see migrations/sqlite.
CREATE TABLE diagnostic_logs (
    id          TEXT COLLATE "C" PRIMARY KEY,
    code        TEXT COLLATE "C" NOT NULL UNIQUE,
    user_id     TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    platform    TEXT COLLATE "C" NOT NULL,
    device      TEXT COLLATE "C" NOT NULL DEFAULT '',
    app_version TEXT COLLATE "C" NOT NULL DEFAULT '',
    user_agent  TEXT COLLATE "C" NOT NULL DEFAULT '',
    note        TEXT COLLATE "C" NOT NULL DEFAULT '',
    body        TEXT COLLATE "C" NOT NULL,
    bytes       BIGINT NOT NULL,
    created_at  BIGINT NOT NULL,
    expires_at  BIGINT NOT NULL
);

CREATE INDEX diagnostic_logs_created ON diagnostic_logs (created_at);
CREATE INDEX diagnostic_logs_user ON diagnostic_logs (user_id, created_at);
CREATE INDEX diagnostic_logs_expires ON diagnostic_logs (expires_at);
