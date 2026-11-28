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
cd web && npm ci && npm test && npm run build
cd ../server && go vet ./... && go test ./...
```

Some server tests run FFmpeg and skip themselves when it is not on `PATH`.

## Pull requests

- Keep one change to a pull request, with tests for what it changes.
- Match the code around it: its naming, its comments, its error messages.
- Never edit an existing database migration; add a new one.
- Update the documentation the change makes wrong, and add a line to
  [CHANGELOG.md](CHANGELOG.md).
- By contributing you agree that your contribution is licensed under the
  Apache License 2.0, like the rest of Reeltinee (section 5 of the license).
