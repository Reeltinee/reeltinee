-- How many days back a channel's archive reaches (source.Item.CatchupDays),
-- for a source that can replay past programmes; 0 for none.
ALTER TABLE catalog_items ADD COLUMN catchup_days INTEGER NOT NULL DEFAULT 0;
