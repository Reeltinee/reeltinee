-- reeltinee: additive
-- Explicit cancellations last for the airing, or until the rule is removed.
CREATE TABLE series_skips (
    series_id TEXT NOT NULL REFERENCES recording_series(id) ON DELETE CASCADE,
    programme_start INTEGER NOT NULL,
    programme_stop INTEGER NOT NULL,
    PRIMARY KEY (series_id, programme_start)
) STRICT;
