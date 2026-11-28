-- Sign-in: local passwords, OIDC identities, device sessions, TV pairing.
-- No token is stored in a form that can be used: tokens are kept as SHA-256
-- hashes, pairing codes as keyed hashes, and the provider's refresh token
-- sealed with the server's key (see internal/auth). Times are Unix seconds.

-- Set when the OIDC provider stopped vouching for a linked user (removed,
-- disabled, out of every admitting group): all their sessions ended, and
-- nothing but a fresh OIDC sign-in, which clears it, lets them back in.
ALTER TABLE users ADD COLUMN oidc_revoked_at INTEGER;

-- A local password. Argon2id in PHC form ($argon2id$v=19$m=...,t=...,p=...$salt$hash);
-- a password imported from the Python server keeps its PBKDF2 form
-- (salt:hex) until its owner next signs in.
CREATE TABLE passwords (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    hash       TEXT NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

-- An OIDC sign-in linked to a user, by the provider's issuer and permanent
-- subject, never by name or email. While a linked user has any session, the
-- provider is asked every 15 minutes whether they are still allowed in,
-- using its latest refresh token, sealed with the server key and never
-- returned to a client.
CREATE TABLE identities (
    issuer        TEXT NOT NULL,
    subject       TEXT NOT NULL,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at    INTEGER NOT NULL,
    last_login_at INTEGER NOT NULL,
    refresh_token TEXT,
    checked_at    INTEGER NOT NULL,
    PRIMARY KEY (issuer, subject)
) STRICT;

CREATE INDEX identities_user ON identities(user_id);

-- A signed-in device. It ends at expires_at, which slides forward with every
-- refresh, or when deleted (sign-out, removal, a reused refresh token, the
-- provider refusing a re-check); its tokens go with it.
CREATE TABLE sessions (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    method       TEXT NOT NULL CHECK (method IN ('password', 'oidc', 'pairing')),
    device_name  TEXT NOT NULL DEFAULT '',
    device_kind  TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    -- When the person last proved who they are (password, provider
    -- auth_time; for a paired TV, its approver's): admin actions need it
    -- within the hour.
    last_auth_at INTEGER NOT NULL
) STRICT;

CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expires ON sessions(expires_at);

-- Every refresh token a session has had, by SHA-256. The one with
-- rotated_at NULL is current; a rotated one presented again after the grace
-- window means the token was copied, and ends the session.
CREATE TABLE refresh_tokens (
    hash       BLOB PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    issued_at  INTEGER NOT NULL,
    rotated_at INTEGER
) STRICT;

CREATE INDEX refresh_tokens_session ON refresh_tokens(session_id);
CREATE UNIQUE INDEX refresh_tokens_current ON refresh_tokens(session_id) WHERE rotated_at IS NULL;
CREATE INDEX refresh_tokens_rotated ON refresh_tokens(rotated_at) WHERE rotated_at IS NOT NULL;

-- Short-lived access tokens, by SHA-256.
CREATE TABLE access_tokens (
    hash       BLOB PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE INDEX access_tokens_session ON access_tokens(session_id);
CREATE INDEX access_tokens_expires ON access_tokens(expires_at);

-- A TV asking to be signed in. The code it shows is kept as a keyed hash,
-- the secret it polls with as SHA-256. pending -> approved (by user_id) ->
-- released (its tokens handed over, exactly once).
CREATE TABLE pairings (
    id          TEXT PRIMARY KEY,
    code_hash   BLOB NOT NULL UNIQUE,
    secret_hash BLOB NOT NULL UNIQUE,
    device_name TEXT NOT NULL DEFAULT '',
    device_kind TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'released')),
    user_id     TEXT REFERENCES users(id) ON DELETE CASCADE,
    approved_at INTEGER,
    -- The approving session's last_auth_at: a TV is never fresher than the
    -- device that let it in.
    approver_auth_at INTEGER,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX pairings_expires ON pairings(expires_at);
