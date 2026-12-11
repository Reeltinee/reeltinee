# Contributing

Bug reports and pull requests are welcome. Reeltinee is maintained by one person
in their spare time, so answers can take a while, and a change that widens
what Reeltinee does (see the [roadmap](ROADMAP.md) for what is and is not
planned) is best discussed in an issue before you write it.

## Reporting a bug

Say which version you run (**Settings, Server** shows it), the browser and
device, the kind of source (Jellyfin, Xtream, an HDHomeRun tuner and so on),
and what you did. For a playback problem, the server's log lines from that
moment help most: each play logs how it was decided (`playback:`). Take out
addresses, account names and tokens before you post a log.

Report a security problem privately; see [SECURITY.md](SECURITY.md).

## Building and testing

[`server/README.md`](server/README.md) has the layout and how to build. In
short, with Go and Node installed:

```sh
cd web && npm ci && npm run typecheck && npm run lint && npm test && npm run build
cd ../server && test -z "$(gofmt -l .)" && go vet ./... && go test -race ./...
go vet -tags seerr ./... && go test -tags seerr ./internal/seerr ./cmd/...
```

These are the main checks CI runs on a pull request.

Some server tests run FFmpeg and skip themselves when it is not on `PATH`.

## Pull requests

- Keep one change to a pull request, with tests for what it changes.
- Match the code around it: its naming, its comments, its error messages.
- Never edit an existing database migration; add a new one.
- A new migration takes the next free number after the newest one on the
  branch you merge into, in both `migrations/sqlite` and `migrations/postgres`,
  with a name no other migration uses. If another pull request takes that
  number first, rebase and take the next free number. The maintainers' CI
  refuses a migration whose number or name is already taken on the target, or
  is lower than the newest migration there, when the pull request is brought
  in. Numbers rather than timestamps on
  purpose: the server's schema version is the newest number applied, so a
  migration must be newer than every one before it either way.
- Update the documentation the change makes wrong, and add a line to
  [CHANGELOG.md](CHANGELOG.md).
- By contributing you agree that your contribution is licensed under the
  Apache License 2.0, like the rest of Reeltinee (section 5 of the license).
