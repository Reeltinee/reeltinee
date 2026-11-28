-- The email the OIDC provider vouches for on an identity: its email claim,
-- lower-cased, kept only while the provider says it is verified, refreshed
-- at every sign-in and re-check, and held by at most one identity (taking
-- it clears it from any other). Unlike users.email, which a user may edit,
-- only the provider sets it. A delegate (internal/agentapi, delegate.go)
-- names a member by it.
ALTER TABLE identities ADD COLUMN email TEXT;

CREATE INDEX identities_email ON identities(email) WHERE email IS NOT NULL;
