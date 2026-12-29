-- reeltinee: additive
-- A profile switch in two steps (server/docs/profiles.md, "Switching in two
-- steps"). A prepared switch belongs to the session it will replace; once
-- confirmed, to the session it made, so an answer that was lost can be asked
-- for again, and then to the ones later switches make of that, so the cookie it
-- replaced stays known. That session's end takes it along. Only digests are kept.
CREATE TABLE profile_switches (
    token_hash    BYTEA PRIMARY KEY,
    parent_id     TEXT COLLATE "C" UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    successor_id  TEXT COLLATE "C" REFERENCES sessions(id) ON DELETE CASCADE,
    profile_id    TEXT COLLATE "C" NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    via_cookie    BIGINT NOT NULL,
    parent_cookie BYTEA,
    pin_state     BYTEA NOT NULL,
    expires_at    BIGINT NOT NULL,
    committed_at  BIGINT,
    CHECK ((parent_id IS NULL) <> (successor_id IS NULL)),
    CHECK ((successor_id IS NULL) = (committed_at IS NULL))
);
CREATE INDEX profile_switches_profile ON profile_switches(profile_id);
CREATE INDEX profile_switches_parent_cookie ON profile_switches(parent_cookie);
CREATE INDEX profile_switches_successor ON profile_switches(successor_id);
