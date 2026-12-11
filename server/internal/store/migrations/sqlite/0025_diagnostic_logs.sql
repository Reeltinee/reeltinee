-- reeltinee: additive
--
-- Logs a member's app sent from Settings, About, Send Log
-- (api/diagnostics.go), for an admin to read. The app takes tokens and
-- credentials out before sending, and the server once more as it stores
-- one. code is the short code the app shows, for the member to quote.
-- platform is the app (web, ios, tvos, android); device and app_version
-- are what it says it is. Each is deleted at expires_at. Times are Unix
-- seconds.
CREATE TABLE diagnostic_logs (
    id          TEXT PRIMARY KEY,
    code        TEXT NOT NULL UNIQUE,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    platform    TEXT NOT NULL,
    device      TEXT NOT NULL DEFAULT '',
    app_version TEXT NOT NULL DEFAULT '',
    user_agent  TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    body        TEXT NOT NULL,
    bytes       INTEGER NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX diagnostic_logs_created ON diagnostic_logs (created_at);
CREATE INDEX diagnostic_logs_user ON diagnostic_logs (user_id, created_at);
CREATE INDEX diagnostic_logs_expires ON diagnostic_logs (expires_at);
