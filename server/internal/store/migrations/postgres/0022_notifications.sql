-- reeltinee: additive
--
-- The same as migrations/sqlite/0022_notifications.sql.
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
    id           TEXT COLLATE "C" PRIMARY KEY,
    user_id      TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind         TEXT COLLATE "C" NOT NULL,
    dedup        TEXT COLLATE "C" NOT NULL,
    title        TEXT COLLATE "C" NOT NULL,
    body         TEXT COLLATE "C" NOT NULL DEFAULT '',
    ref          TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL,
    seen_at      BIGINT,
    dismissed_at BIGINT,
    pushed_at    BIGINT,
    UNIQUE (user_id, dedup)
);

CREATE INDEX notifications_user ON notifications(user_id, created_at);

-- keep_requests: the titles a person asked Seerr for through Reeltinee
-- (keep.go), checked as them until Seerr says they're in the library.
CREATE TABLE keep_requests (
    user_id      TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind         TEXT COLLATE "C" NOT NULL,
    tmdb         BIGINT NOT NULL,
    title        TEXT COLLATE "C" NOT NULL DEFAULT '',
    requested_at BIGINT NOT NULL,
    checked_at   BIGINT NOT NULL DEFAULT 0,
    -- When Seerr first said it's available; ready_at when the member was told.
    available_at BIGINT,
    ready_at     BIGINT,
    PRIMARY KEY (user_id, kind, tmdb)
);

-- notify_follows: for each series a person follows (favorited), when its
-- newest episode was added as of the last check; an episode added after
-- that is new.
CREATE TABLE notify_follows (
    user_id    TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    series_ref TEXT COLLATE "C" NOT NULL,
    newest_at  BIGINT NOT NULL,
    checked_at BIGINT NOT NULL,
    PRIMARY KEY (user_id, series_ref)
);

-- push_devices: the APNs device tokens of a person's iPhones and iPads
-- that allowed notifications. sandbox is set for a development build's
-- token, which only APNs' sandbox accepts.
CREATE TABLE push_devices (
    token      TEXT COLLATE "C" PRIMARY KEY,
    user_id    TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    platform   TEXT COLLATE "C" NOT NULL,
    sandbox    BIGINT NOT NULL DEFAULT 0 CHECK (sandbox IN (0, 1)),
    created_at BIGINT NOT NULL,
    seen_at    BIGINT NOT NULL
);

CREATE INDEX push_devices_user ON push_devices(user_id);
