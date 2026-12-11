-- reeltinee: additive
--
-- Offline downloads (api/downloads.go); see migrations/sqlite.
CREATE TABLE downloads (
    id           TEXT COLLATE "C" PRIMARY KEY,
    user_id      TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_ref     TEXT COLLATE "C" NOT NULL,
    source_id    TEXT COLLATE "C" NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    kind         TEXT COLLATE "C" NOT NULL,
    title        TEXT COLLATE "C" NOT NULL DEFAULT '',
    series_title TEXT COLLATE "C" NOT NULL DEFAULT '',
    series_id    TEXT COLLATE "C" NOT NULL DEFAULT '',
    season       BIGINT NOT NULL DEFAULT 0,
    episode      BIGINT NOT NULL DEFAULT 0,
    height       BIGINT NOT NULL,
    state        TEXT COLLATE "C" NOT NULL,
    progress     DOUBLE PRECISION NOT NULL DEFAULT 0,
    error        TEXT COLLATE "C" NOT NULL DEFAULT '',
    attempts     BIGINT NOT NULL DEFAULT 0,
    duration_ms  BIGINT NOT NULL DEFAULT 0,
    bytes        BIGINT NOT NULL DEFAULT 0,
    playlist     TEXT COLLATE "C" NOT NULL DEFAULT '',
    files_prefix TEXT COLLATE "C" NOT NULL DEFAULT '',
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL,
    ready_at     BIGINT,
    expires_at   BIGINT NOT NULL,
    UNIQUE (user_id, item_ref)
);

CREATE INDEX downloads_state ON downloads (state, created_at);
CREATE INDEX downloads_expires ON downloads (expires_at);
CREATE INDEX downloads_source ON downloads (source_id);

CREATE TABLE download_files (
    prefix      TEXT COLLATE "C" PRIMARY KEY,
    download_id TEXT COLLATE "C" NOT NULL,
    delete_at   BIGINT NOT NULL
);

CREATE INDEX download_files_download ON download_files (download_id);
CREATE INDEX download_files_delete ON download_files (delete_at);

CREATE TABLE download_denied (
    user_id    TEXT COLLATE "C" PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    created_at BIGINT NOT NULL
);
