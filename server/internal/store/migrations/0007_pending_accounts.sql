-- An account on a per-user source set aside for someone by email, before
-- they first sign in with OIDC (OIDC users are created then). The first
-- OIDC sign-in whose provider gives this email, not marked unverified,
-- turns it into their source_accounts row (unless they already have one)
-- and deletes it. email is kept trimmed and in lower case.
CREATE TABLE pending_source_accounts (
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    email      TEXT NOT NULL,
    account_id TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (source_id, email)
) STRICT;

CREATE INDEX pending_source_accounts_email ON pending_source_accounts(email);
