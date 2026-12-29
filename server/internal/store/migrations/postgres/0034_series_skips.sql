-- reeltinee: additive
-- Explicit cancellations last for the airing, or until the rule is removed.
CREATE TABLE series_skips (
    series_id TEXT COLLATE "C" NOT NULL REFERENCES recording_series(id) ON DELETE CASCADE,
    programme_start BIGINT NOT NULL,
    programme_stop BIGINT NOT NULL,
    PRIMARY KEY (series_id, programme_start)
);
