-- reeltinee: additive
-- Only the digest of the single-use credential reaches the database.
CREATE TABLE household_invitations (
    id            TEXT PRIMARY KEY,
    household_id  TEXT NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    issued_by     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash    BLOB NOT NULL UNIQUE,
    expires_at    INTEGER NOT NULL
) STRICT;
CREATE INDEX invitations_household ON household_invitations(household_id);
