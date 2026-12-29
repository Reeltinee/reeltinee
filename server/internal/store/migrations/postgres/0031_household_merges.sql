-- reeltinee: additive
--
-- What each household merge moved (migrations/sqlite/0031_household_merges.sql).
CREATE TABLE household_merges (
    id           TEXT COLLATE "C" PRIMARY KEY,
    household_id TEXT COLLATE "C" NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    merged_at    BIGINT NOT NULL,
    merged_by    TEXT COLLATE "C" NOT NULL,
    record       TEXT COLLATE "C" NOT NULL CHECK (record IS JSON)
);
CREATE INDEX household_merges_household ON household_merges(household_id);
