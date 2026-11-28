# Security

## Reporting a vulnerability

Please report a vulnerability privately, not in a public issue: use
**Report a vulnerability** under this repository's **Security** tab on GitHub
(a private security advisory). Say what you found, how to reproduce it, and
which version or commit you tested.

Reeltinee is maintained by one person in their spare time. Expect an answer
within about a week; a fix follows as fast as its severity warrants, and you
will be credited in the release notes unless you would rather not be.

## Supported versions

Only the latest release gets security fixes.

## What counts

Reeltinee is meant to be reachable from the internet behind a reverse proxy that
terminates TLS, so anything that lets someone who is not signed in read or
change data, lets a user reach what their groups do not allow, or makes the
server request addresses it should not, is in scope.

Admins are trusted: an admin can add a source at any address the server's
network settings allow, and can read everything. Problems that need an
admin's account to exploit are bugs, and welcome as ordinary issues.

## Running it safely

- `/data` holds your sources' credentials in the clear (`reeltinee.db`) and the
  key that seals sign-in tokens (`secret.key`): keep it readable by the
  container's user only, and encrypt backups.
- A new user who is in no group that limits sources sees every enabled source.
  Put people in groups before you add sources they shouldn't see
  (server/README.md, "Sources and access").
- Put Reeltinee behind a reverse proxy that terminates TLS before it is
  reachable from outside your network, and set `REELTINEE_TRUSTED_PROXIES`
  (docs/reverse-proxy.md).
