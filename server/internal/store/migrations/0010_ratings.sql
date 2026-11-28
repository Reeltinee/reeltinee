-- Review-site scores (issue 153).
--
-- The scores a source gives with an item (Jellyfin's Rotten Tomatoes critic
-- rating, Plex's rating images), as JSON: {"imdb": 7.8, "rt_critic": 92,
-- "rt_audience": 88, "tmdb": 7.4}, each key only when known; '' for none.
ALTER TABLE catalog_items ADD COLUMN ratings TEXT NOT NULL DEFAULT '';

-- Scores fetched from MDBList (internal/ratings) by an item's IMDb or TMDb
-- ID, kept for weeks so the free tier's daily requests go a long way. key
-- is "imdb:tt0111161" or "tmdb:movie:278" / "tmdb:show:1399". ratings is
-- JSON as above, '{}' when MDBList knows the title but has no scores, or
-- NULL when it doesn't know the title. fetched_at is Unix seconds; a row's
-- age decides when it is asked for again.
CREATE TABLE external_ratings (
    key        TEXT PRIMARY KEY,
    ratings    TEXT CHECK (ratings IS NULL OR json_valid(ratings)),
    fetched_at INTEGER NOT NULL
) STRICT;

CREATE INDEX external_ratings_fetched ON external_ratings (fetched_at);
