-- A user's preferences (audio and subtitle language, the start page,
-- hidden channels and the like), the same on all their devices: one JSON
-- object per user, holding only what they changed from the defaults. The
-- API checks every value it stores (see internal/api/preferences.go).
CREATE TABLE user_preferences (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    value      TEXT NOT NULL CHECK (json_valid(value)),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
