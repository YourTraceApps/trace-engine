# Jobs

A job is a program run once for each input, spread across your computers. Programs are built for WebAssembly (WASI preview 1), so one build runs on every system and chip.

## From the command line

Making photos smaller comes with Trace Engine, so it needs no program:

```sh
gatewayd run photos --each photos/*.jpg --out smaller
```

With a program of your own:

```sh
GOOS=wasip1 GOARCH=wasm go build -o thumbs.wasm ./kit/examples/jobs/thumbs
gatewayd run thumbs.wasm --each photos/*.jpg --out small
```

On a Mac, `gatewayd` is at `/Applications/Trace Engine.app/Contents/MacOS/gatewayd`. On Windows and Linux the desktop program is `traceengine`, and on a Linux server `trace-engine`; both take the same commands.

A program finds its input in `/in` and saves results in `/out`. In arguments after `--`, `{in}` is the input's path and `{out}` the results folder. Given no arguments, a program with an input gets those two.

## Which computers take part

Trace Engine chooses. A piece goes to the least busy computer, and between equals to the strongest, so a job of one piece usually runs on another computer if one is free. The computer you start it on can always take part. The others can too: connecting two computers turns on **Run jobs for your other computers** on both, unless its owner has already turned it off (`jobs off` without a screen). Its sharing rules cover jobs too, and a piece stops and moves elsewhere when they stop allowing work. A computer answering a question takes no new piece until it has finished.

## What a program can and can't do

It sees its input, `/out`, its arguments, the time and random numbers. It has no access to the computer's files, the network or the environment: `/in` and `/out` exist only in memory. It uses the processor only, on one thread.

| Limit for each piece | Default | Most |
|---|---|---|
| Memory | 1 GB | 4 GB |
| Time | 10 minutes | 1 hour |
| Input | | 64 MB |
| Results | | 256 MB, 10,000 files |

A job can have 10,000 pieces. Results are kept for a day, and only while Trace Engine keeps running.

## From an app

An app uses its usual address and key, once its owner allows it under Settings › Apps.

| Request | Does |
|---|---|
| `POST /v1/jobs/programs` | Takes the program as the body; answers `{"id"}` |
| `POST /v1/jobs` | `program` is that id, or `photos` for the one that comes with Trace Engine. `{"program", "name", "args", "memory_mb", "timeout_seconds"}`; answers `{"id"}` |
| `POST /v1/jobs/{id}/pieces?name=a.jpg` | Adds a piece with the body as its input. It starts as soon as a computer has room |
| `POST /v1/jobs/{id}/close` | No more pieces are coming |
| `GET /v1/jobs/{id}` | `state` is `running`, `done`, `failed` or `stopped`, with counts, `seconds_left` and `errors` |
| `GET /v1/jobs/{id}/pieces/{n}` | What the piece printed, and its files' names |
| `GET /v1/jobs/{id}/pieces/{n}/files` | Its files, as a tar |
| `DELETE /v1/jobs/{id}` | Stops the job |

A piece that fails is tried on one other computer. The rest of the job carries on, and the job ends as `failed`.

## Signing on a Mac

Programs are compiled as they start. A gateway signed with the hardened runtime needs `packaging/gatewayd.entitlements`, or the first job ends it.
