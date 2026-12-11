-- Klieg's own watch state for shared sources (per-user sources like Jellyfin
-- keep state at the source). Positions are milliseconds; times are Unix
-- seconds. A position at or past 95% of its duration is stored played with
-- position 0, so "continue watching" never offers a film at its credits.

CREATE TABLE watch_state (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id   TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id     TEXT NOT NULL,
    position_ms INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    played      INTEGER NOT NULL DEFAULT 0 CHECK (played IN (0, 1)),
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, source_id, item_id)
) STRICT;

-- "Continue watching": the newest unfinished entries for a user.
CREATE INDEX watch_state_continue ON watch_state(user_id, updated_at DESC);

-- Favorites, one row per item.
CREATE TABLE favorites (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id    TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, source_id, item_id)
) STRICT;

-- Live view counts: how often a user has watched a live channel.
CREATE TABLE live_views (
    user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    item_id   TEXT NOT NULL,
    count     INTEGER NOT NULL DEFAULT 0 CHECK (count >= 0),
    last_at   INTEGER NOT NULL,
    PRIMARY KEY (user_id, source_id, item_id)
) STRICT;
