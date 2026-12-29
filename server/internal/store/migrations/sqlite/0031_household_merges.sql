-- reeltinee: additive
--
-- What each household merge moved (internal/api/household_merge.go): one
-- row per merge, with where every login, profile, recording and series rule
-- came from, as JSON of ids and the joined households' names and source
-- limits. A merge deletes the households that joined, so this is the only
-- record of who was apart before. merged_by is the admin's login id, kept
-- if that login is removed.
CREATE TABLE household_merges (
    id           TEXT PRIMARY KEY,
    household_id TEXT NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    merged_at    INTEGER NOT NULL,
    merged_by    TEXT NOT NULL,
    record       TEXT NOT NULL CHECK (json_valid(record))
) STRICT;
CREATE INDEX household_merges_household ON household_merges(household_id);
