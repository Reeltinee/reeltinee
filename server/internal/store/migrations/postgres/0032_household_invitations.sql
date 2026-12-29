-- reeltinee: additive
-- Only the digest of the single-use credential reaches the database.
CREATE TABLE household_invitations (
    id            TEXT COLLATE "C" PRIMARY KEY,
    household_id  TEXT COLLATE "C" NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    issued_by     TEXT COLLATE "C" NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash    BYTEA NOT NULL UNIQUE,
    expires_at    BIGINT NOT NULL
);
CREATE INDEX invitations_household ON household_invitations(household_id);
