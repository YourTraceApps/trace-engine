<div align="center">

<img src="docs/images/logo.png" width="112" alt="Trace Engine">

# Trace Engine

**Connect the computers you own, and use them as one.**

[![Licence: Apache 2.0](https://img.shields.io/badge/licence-Apache_2.0-1d2a3f)](LICENSE)
![Works on Mac, Windows and Linux](https://img.shields.io/badge/works_on-Mac_·_Windows_·_Linux-5c7a63)
[![Contributions welcome](https://img.shields.io/badge/contributions-welcome-b8743f)](IDEAS.md)

[Get started](#get-started) · [Connect an app](#connect-an-app) · [How it works](docs/how-it-works.md) · [Contribute](IDEAS.md)

</div>

![The Computers tab: a Mac mini, a MacBook Air, a home server and a PC working together](docs/images/hero.png)

Trace Engine runs AI models on your own computers and lets the apps you
approve use them. Pair your computers with a short code, and each question
goes to whichever one is free and has the right model. Your apps see one
address.

## What it does

| Feature | What you get |
|---|---|
| **Runs AI on your computer** | Recommends a model for your memory, downloads it and keeps it answering. |
| **Shares work across your computers** | Questions go to the best computer that's free. Each one keeps its own rules about when it helps. |
| **Runs bigger models** | Up to four computers can hold one model between them. One computer can also use its storage to run a model larger than its memory. |
| **Runs jobs** | Give it a program and a folder of files, and it shares the files out. Each program runs sealed off from your files and the network. |
| **Connects your apps** | An app asks once and you approve it. It gets its own key, which you can take away. |
| **Pairs phones and laptops** | Scan a code with Trace Chat and ask from anywhere on your network. |
| **Works with coding tools** | Speaks the chat completions, messages and responses APIs. |
| **Reaches online models, if you choose** | Off until you add your own key. Personal details are swapped out, and you see each question before it goes. |

## Get started

Download it from [Releases](https://github.com/YourTraceApps/trace-engine/releases/latest):

| Computer | File | Then |
|---|---|---|
| **Mac** (Apple silicon, macOS 26) | `TraceEngine-….dmg` | Open it and drag Trace Engine to Applications. |
| **Windows** (10 or 11) | `TraceEngine-…-windows.zip` | Extract it and open `TraceEngine.exe`. It isn't signed yet, so Windows asks first: **More info**, then **Run anyway**. |
| **Linux desktop** | `trace-engine-…-linux-….tar.gz` | Unpack it and run `./install.sh`. |
| **Linux server, no screen** | `trace-engine-server-…-linux-….tar.gz` | Unpack it and run `./install.sh`, then see below. |

On Linux, `amd64` is for Intel and AMD chips and `arm64` is for ARM ones.
`SHA256SUMS.txt` lists each file's checksum.

> [!NOTE]
> This is the first version. If something doesn't work on your computers,
> please [open an issue](https://github.com/YourTraceApps/trace-engine/issues/new/choose).

### On a Linux server

```sh
trace-engine join           # add it to your other computers
                            # (run trace-engine add on the other, if it has no screen either)
trace-engine share always   # work for them whenever it's on
```

### Build it yourself

You need [Go 1.26](https://go.dev/dl/) or later.

```sh
./scripts/build-app.sh      # Mac, with Swift 6.2: makes build/Trace Engine.app
./scripts/build-desktop.sh  # Windows and Linux, with Docker running: fills dist/
./scripts/build-server.sh   # Linux servers: fills dist/server/
```

### Add your other computers

1. On one computer, open **Settings › Computers** and choose **Add a Computer**.
2. On the other, choose **Join Your Other Computers**.
3. Check both show the same code, and confirm.

## Connect an app

An app shows a short code, Trace Engine shows the same one, and you approve
it. The app then uses any OpenAI client:

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:47631/v1", api_key="sk-local-…")
```

[`kit/`](kit/README.md) has a ready-made Connect Trace button for SwiftUI,
and the same steps in Python and TypeScript.

## Run a job

Shrink a folder of photos, using every computer that has jobs turned on:

```sh
go build -o bin/ ./cmd/...
GOOS=wasip1 GOARCH=wasm go build -o thumbs.wasm ./kit/examples/jobs/thumbs
./bin/gatewayd run thumbs.wasm --each photos/*.jpg --out small
```

[More about jobs](docs/jobs.md)

## Privacy and security

- Trace Engine takes requests from apps on this computer only, and refuses
  web pages.
- Your computers recognise each other by certificate and talk over an
  encrypted connection on your own network.
- Prompts, answers and keys are never logged.

It controls the apps that connect through it. The model runtime underneath,
[Ollama](https://ollama.com), has its own local port that other programs on
your computer can use. [SECURITY.md](SECURITY.md) sets out what is and isn't
protected, and how to report a problem privately.

## Contributing

Help is welcome, whether that's code or trying it on your hardware.
[IDEAS.md](IDEAS.md) lists good places to start, small to large, and
[CONTRIBUTING.md](CONTRIBUTING.md) covers building, testing and where things
are.

## Editions

This repository is the whole free Trace Engine. A separate, paid edition for
offices is built on top of it, through the hooks in
[`docs/extending.md`](docs/extending.md).

## Licence

[Apache License 2.0](LICENSE). Third-party software is listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
