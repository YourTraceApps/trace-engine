# Good places to contribute

The core of Trace Engine stays small: connect the computers you own, send
each question to the right one, and spread jobs across them. The things
below would make it more useful, and nobody is building them yet
([ROADMAP.md](ROADMAP.md) has what is being worked on). Pick one,
open an issue to say so, and read [CONTRIBUTING.md](CONTRIBUTING.md).

## Small, good for a first change

- **Try it on your hardware and say what happened.** Graphics cards from AMD
  and Intel are found in `internal/models/gpu_cards*.go`, which has had
  little use on real cards. Run `gatewayd status` and open an issue with the
  card, the system and the line it printed.
- **Speeds for more cards and chips.** The tables in
  `internal/models/bandwidth.go`. Add where the figure comes from.
- **More example jobs.** `kit/examples/jobs` has a photo shrinker. Others
  that suit many files at once: converting, searching, checking, resizing.
  A program in Rust or C would be welcome too.
- **Tests for the server commands and card finding**: `internal/jobcmd` and
  `internal/models/gpu_cards.go`.

## Medium

- **More jobs that need no program.** Making photos smaller is the first:
  `internal/jobs/ready`. Reading text out of scans is a good next one.
- **Open a connected app from the Windows and Linux window.** The Mac app
  does this today (`appURL` in `Theme.swift`).
- **Jobs from Python and TypeScript.** Small helpers beside the ones in
  `kit/`, over the requests in `docs/jobs.md`.
- **Jobs that survive a restart.** `internal/jobs/keeper.go` keeps them in
  memory today.
- **Easier installs for servers.** A `.deb`, a container image, a Homebrew
  formula. `packaging/server/install.sh` shows what each has to do.

## Support for a specific app

Any app with a window can run on another computer today. Some need more than
a window: dictation has to hear you, start from a key you press in any app,
and type where you are. That is what app support adds, one app at a time.

It lives on the
[`app-support`](https://github.com/YourTraceApps/trace-engine/tree/app-support)
branch, with [Handy](https://handy.computer) as the first and a
[guide to adding another](https://github.com/YourTraceApps/trace-engine/blob/app-support/docs/app-support.md).
Good ones to try next: other dictation apps, clipboard managers, launchers,
screenshot tools and calls.

## Large: talk to us first

- **Connect over Tailscale, or something like it.** Computers find each other
  on the same network today. With [Tailscale](https://tailscale.com),
  [Headscale](https://github.com/juanfont/headscale) or plain WireGuard, a
  laptop could keep using the computers at home from anywhere, with no Trace
  server in between. `Discovery` in `internal/pool/discovery.go` is the place
  to start: a second one could list the person's own devices on that network.
  Connecting must still take the code on both screens, and the same
  certificate checks.
- **Pictures.** `/v1/images/generations`, with
  [stable-diffusion.cpp](https://github.com/leejet/stable-diffusion.cpp) as
  a hidden helper on the computer best suited to it.
- **Speech to text.** `/v1/audio/transcriptions`, the same way, with
  [whisper.cpp](https://github.com/ggml-org/whisper.cpp).
- **Always-on services.** Keep a program such as a database or an automation
  tool running on one of your computers, and start it on another if that one
  goes away. Its data has to move with it, which is the hard part.
- **Container jobs.** Jobs are sealed WebAssembly programs today. Containers
  would run almost anything, but need limits as firm as the ones in
  `internal/jobs/box.go`, and their own switch.

A helper program must be pinned to one release and checked against its
SHA-256 before it runs, as `internal/llamacpp` does. Work for other
computers always passes the owner's rules (`internal/rules`) first.
