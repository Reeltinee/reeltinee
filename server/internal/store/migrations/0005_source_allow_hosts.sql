-- Hosts an admin trusts for a source even where source.CheckURL would refuse
-- the address (a tuner or media server on loopback, say): a JSON array of
-- entries "host" or "host:port" (host a name or IP literal, an IPv6 one
-- bracketed with a port), enforced by the source's guarded HTTP client
-- (internal/api/guard.go).
ALTER TABLE sources ADD COLUMN allow_hosts TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allow_hosts));

-- Goes up by one with every update to a source, so an admin update that
-- read an older version is refused (409) instead of overwriting a change
-- made since.
ALTER TABLE sources ADD COLUMN version INTEGER NOT NULL DEFAULT 0;
