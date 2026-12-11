-- reeltinee: additive
--
-- "Ready for you" (internal/api/notify.go): what is waiting for a person,
-- and the state the server keeps to find it. Times are Unix seconds.

-- notifications: one thing ready for one person. kind is requested (a
-- title they kept is in the library), recording (a recording they
-- scheduled finished) or episode (a new episode of a series they follow).
-- dedup is unique per person, so an event found twice is one item. ref is
-- the API ref of what to open ('' for none). seen_at is when they opened
-- Home after it arrived (the badge counts the unseen); dismissed_at hides
-- it from the row; pushed_at is when it went to their iPhones.
CREATE TABLE notifications (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    dedup        TEXT NOT NULL,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    ref          TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    seen_at      INTEGER,
    dismissed_at INTEGER,
    pushed_at    INTEGER,
    UNIQUE (user_id, dedup)
) STRICT;

CREATE INDEX notifications_user ON notifications(user_id, created_at);

-- keep_requests: the titles a person asked Seerr for through Reeltinee
-- (keep.go), checked as them until Seerr says they're in the library.
CREATE TABLE keep_requests (
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    tmdb         INTEGER NOT NULL,
    title        TEXT NOT NULL DEFAULT '',
    requested_at INTEGER NOT NULL,
    checked_at   INTEGER NOT NULL DEFAULT 0,
    -- When Seerr first said it's available; ready_at when the member was told.
    available_at INTEGER,
    ready_at     INTEGER,
    PRIMARY KEY (user_id, kind, tmdb)
) STRICT;

-- notify_follows: for each series a person follows (favorited), when its
-- newest episode was added as of the last check; an episode added after
-- that is new.
CREATE TABLE notify_follows (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    series_ref TEXT NOT NULL,
    newest_at  INTEGER NOT NULL,
    checked_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, series_ref)
) STRICT;

-- push_devices: the APNs device tokens of a person's iPhones and iPads
-- that allowed notifications. sandbox is set for a development build's
-- token, which only APNs' sandbox accepts.
CREATE TABLE push_devices (
    token      TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    platform   TEXT NOT NULL,
    sandbox    INTEGER NOT NULL DEFAULT 0 CHECK (sandbox IN (0, 1)),
    created_at INTEGER NOT NULL,
    seen_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX push_devices_user ON push_devices(user_id);
