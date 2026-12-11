-- reeltinee: additive
--
-- Offline downloads (api/downloads.go): a member's copy of a film or
-- episode from their own media library, converted on the server and kept
-- on their device. Times are Unix seconds.
--
-- downloads: one per member and title. state is queued, preparing, ready
-- or failed. series_id is an episode's series at its source (a kids
-- profile's sync checks its rating in the catalog). expires_at is when the device's copy stops playing unless
-- the app syncs first (each sync moves it on). playlist is the copy's HLS
-- media playlist with its segment names, once it is ready.
CREATE TABLE downloads (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_ref     TEXT NOT NULL,
    source_id    TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    title        TEXT NOT NULL DEFAULT '',
    series_title TEXT NOT NULL DEFAULT '',
    series_id    TEXT NOT NULL DEFAULT '',
    season       INTEGER NOT NULL DEFAULT 0,
    episode      INTEGER NOT NULL DEFAULT 0,
    height       INTEGER NOT NULL,
    state        TEXT NOT NULL,
    progress     REAL NOT NULL DEFAULT 0,
    error        TEXT NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    duration_ms  INTEGER NOT NULL DEFAULT 0,
    bytes        INTEGER NOT NULL DEFAULT 0,
    playlist     TEXT NOT NULL DEFAULT '',
    files_prefix TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    ready_at     INTEGER,
    expires_at   INTEGER NOT NULL,
    UNIQUE (user_id, item_ref)
) STRICT;

CREATE INDEX downloads_state ON downloads (state, created_at);
CREATE INDEX downloads_expires ON downloads (expires_at);
CREATE INDEX downloads_source ON downloads (source_id);

-- download_files: copies' files in storage, each run of a copy under its
-- own prefix (downloads.files_prefix is the current one), deleted at
-- delete_at or once its download is gone. No foreign key, so a deleted
-- member's or source's copies are still found and deleted.
CREATE TABLE download_files (
    prefix      TEXT PRIMARY KEY,
    download_id TEXT NOT NULL,
    delete_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX download_files_download ON download_files (download_id);
CREATE INDEX download_files_delete ON download_files (delete_at);

-- download_denied: members an admin doesn't allow to download.
CREATE TABLE download_denied (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL
) STRICT;
