-- Whether a film or series is a stream the source relays from elsewhere
-- (source.Item.Remote: a Gelato item in Jellyfin) rather than a file it
-- holds. A local copy of the same title wins over it in dedup.
ALTER TABLE catalog_items ADD COLUMN remote INTEGER NOT NULL DEFAULT 0 CHECK (remote IN (0, 1));
