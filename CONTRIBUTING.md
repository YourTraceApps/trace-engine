# Contributing

Thanks for looking. Small, focused changes are the easiest to review.

## Before you start

- Want something to work on? [IDEAS.md](IDEAS.md) has a list, small to large.
- For anything larger than a fix, open an issue first and say what you want
  to change and why. It saves you writing something that cannot be merged.
- Security problems do not go in issues. Report them
  [privately](https://github.com/YourTraceApps/trace-engine/security/advisories/new).

## Building and checking

You need Go 1.26 or later; the Mac app also needs Swift 6.2 on macOS 26.

    go build ./...
    go vet ./...
    go test -p 2 ./...
    cd app && swift build && swift test

To make the apps people install:

    ./scripts/build-app.sh      # Mac: build/Trace Engine.app
    ./scripts/build-desktop.sh  # Windows and Linux, with Docker running: dist/
    ./scripts/build-server.sh   # Linux servers: dist/server/

`internal/pool` and `internal/server` are the slow packages (about half a
minute each). `test/pool-docker` runs real gateways in containers and needs
Docker; its README says what each script checks. Run the one that covers
what you changed.

A change is ready when `go vet` is clean, the tests pass, and new behaviour
has a test.

## What a change should look like

- Code is formatted with `gofmt`.
- Comments say what the code is for, in plain words. They do not point at
  documents that are not in this repository.
- The gateway listens on this computer only. A change that makes it listen
  more widely, or lets a web page reach it, needs a very good reason.
- Nothing that passes through the gateway is logged: no prompts, no
  answers, no keys, no pairing codes.
- Words the apps show people are plain: they do not name the model runtime
  or how computers are joined, and they say what something does rather than
  what it does not.
- The phone and pool wire formats are shared with other apps and with
  computers running older builds. Add fields; do not change or remove them.
- New dependencies need a reason and a licence that fits Apache-2.0. Add
  them to `THIRD_PARTY_NOTICES.md`.

## Where things are

| Path | What |
|---|---|
| `cmd/gatewayd` | the gateway |
| `cmd/gatewayctl` | keys and approvals from the command line |
| `cmd/traceengine` | the Windows and Linux app (tray, windows, gateway in one file) |
| `app/` | the Mac app (Swift) |
| `internal/server` | the gateway's routes |
| `internal/pool` | pairing, the pool, phones, tunnels, combining plans |
| `internal/jobs`, `internal/jobcmd` | jobs, and the commands for a computer with no screen |
| `internal/connect`, `internal/auth` | approving apps, and their keys |
| `internal/cloud`, `internal/cloak` | online models, and scrubbing |
| `internal/desktopui`, `internal/desktopapp` | the Windows and Linux windows |
| `kit/` | the Connect Trace button for other apps |
| `test/pool-docker` | pools of real gateways in Docker |
| `packaging/`, `scripts/` | building the apps |

## Extension points

`docs/extending.md` describes the hooks a separate edition attaches
through. They must keep doing nothing when no extension is registered, and
this repository must build, run and pass its tests with none.

## Licence

By contributing you agree that your contribution is licensed under the
Apache License 2.0, as the rest of the project is.
