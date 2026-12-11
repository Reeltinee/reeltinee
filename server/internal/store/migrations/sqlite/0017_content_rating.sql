-- reeltinee: additive
-- Age ratings, for the kids profile.
--
-- content_rating is the rating the source gave a film or series, as it
-- wrote it ("PG-13", "TV-MA", "DE-12"); '' for none. content_age is the
-- youngest age it is meant for, worked out when the item is indexed
-- (catalog.ContentAge), -1 when there is no rating or it isn't understood,
-- so a query filters with one integer comparison. Rows indexed before this
-- migration are unrated until the next index run writes them again (their
-- row hash changes once a source gives a rating).
ALTER TABLE catalog_items ADD COLUMN content_rating TEXT NOT NULL DEFAULT '';
ALTER TABLE catalog_items ADD COLUMN content_age INTEGER NOT NULL DEFAULT -1;
