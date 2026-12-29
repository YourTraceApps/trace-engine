<div align="center">

<img src="docs/images/logo.png" width="112" alt="Trace Engine">

# Trace Engine

**Connect the computers you own, and use them as one.**

[![Licence: Apache 2.0](https://img.shields.io/badge/licence-Apache_2.0-1d2a3f)](LICENSE)
![Works on Mac, Windows and Linux](https://img.shields.io/badge/works_on-Mac_·_Windows_·_Linux-5c7a63)
[![Contributions welcome](https://img.shields.io/badge/contributions-welcome-b8743f)](IDEAS.md)

[Get started](#get-started) · [Connect an app](#connect-an-app) · [How it works](docs/how-it-works.md) · [Roadmap](ROADMAP.md) · [Contribute](IDEAS.md)

</div>

![Four computers connected in Trace Engine. Blender and Xcode run on the Mac mini, and Firefox on the home server, each used from this Mac](docs/images/hero.png)

<sub>The app's own screens, with example computers.</sub>

More computer, from the computers you already own. Connect a Mac mini, a PC or
a Linux server with a short code. What your apps ask
for then runs on whichever computer is free, or several at once. You can always see where each one ran.

You can also choose which computer each of your apps runs on, and use it from
the one in front of you. [The roadmap](ROADMAP.md) says where it's going next.

## What it does

| Feature | What you get |
|---|---|
| **Adds your computers together** | One picture of the processors, graphics, memory and free storage you own, and what each computer is doing. |
| **Runs your apps on another computer** | Choose where each app runs. Its window opens on your computer, and the other one does the work. |
| **Keeps files on another computer** | Turn on a folder there, and open it from yours like a drive. |
| **Shares out big jobs** | An app, or a program of your own, can give Trace Engine many files to work through. Every free computer takes some. Each job runs sealed off from your files and the network. |
| **Runs AI models** | Recommends one for your memory, and sends each question to the best computer that's free. |
| **Runs bigger models** | Up to four computers can hold one model between them. One computer can also use its storage to run a model larger than its memory. |
| **Respects whoever is using a computer** | Each one keeps its own rules. To begin with, a laptop helps only while it's plugged in and nobody is using it, and a desktop helps at any time. |
| **Connects your apps** | An app asks once and you approve it. It gets its own key, which you can take away. |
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
> Trace Engine is new. If something doesn't work on your computers,
> please [open an issue](https://github.com/YourTraceApps/trace-engine/issues/new/choose).

### On a Linux server

Add it from your own computer, over the SSH login you already use. There is
nothing to do on the server. In the Mac app: **Settings › Computers › Add a
Server…**. In a terminal:

```sh
trace-engine add you@server
```

Or on the server itself:

```sh
trace-engine join           # add it to your other computers
                            # (run trace-engine add on the other, if it has no screen either)
trace-engine share always   # work for them whenever it's on
```

### Run an app on another computer

Open **Settings › Apps** and choose a computer beside the app. From then on it
opens there, from its usual icon, with its window on yours. Apps run on a Mac
or a Linux computer, a server with no screen included, and a Linux one can add
the app for you. An app starts fresh there, so sign in to it once.

On a Mac that runs apps for the others, turn on **Let my other computers use
this Mac's apps** there first. Your other computers can then open any app on it,
a terminal included, and use it as you would, so connect only computers you own.

![Apps: Blender and Xcode on a Mac mini, Firefox, LibreOffice and Obsidian on a home server, all opened from this Mac](docs/images/apps.png)

### Keep files on another computer

Each computer can offer one folder, and the others open it like a drive: in the
Mac app, **Settings › Computers › Storage**. On a server, run
`trace-engine storage on`, or `trace-engine storage on <folder>` to choose
where. It is off until you turn it on, or add a server with **Add a Server**,
which turns on its apps and storage for you. Nothing outside the folder can be
reached. A deleted file stays in `.trace-deleted` there for 30 days, and so does
the old copy when you save over one that is more than ten minutes old.
This is a place to keep files, not a backup: each is on one computer only.

### Build it yourself

You need [Go 1.26](https://go.dev/dl/) or later.

```sh
./scripts/build-app.sh      # Mac, with Swift 6.2: makes build/Trace Engine.app
./scripts/build-desktop.sh  # Windows and Linux, with Docker running: fills dist/
./scripts/build-server.sh   # Linux servers: fills dist/server/
```

### Add your other computers

1. Open Trace Engine on both, on the same network.
2. On one, open **Settings › Computers** and press **Connect** beside the other.
3. Check both show the same code, and press **Codes Match** on each.

A computer can be found only while its app is open, and only if you leave
**Let other computers find this one** on.

## Ways to set it up

Start with the first one. The rest are changes you can make at any time.

| You want | Do this |
|---|---|
| **The simple setup:** two computers helping each other | Install it on both and press **Connect**. Nothing else to choose. |
| A Mac mini or PC that does the heavy work | Leave it on. Desktops help at any time unless you change that. |
| A Linux server with no screen | Run `trace-engine join`, then `trace-engine share always`. |
| A computer that helps only when you're away from it | Turn on **Only when I'm not using it** in **Settings › Computers**. |
| Jobs and no AI | Choose **Not Now** when setup offers AI models. |
| AI on your strongest computer, for all of them | Download the model there, and choose it on the others in **Settings › AI Models**. |
| Your own apps to use it | Add the Connect Trace button, below. |

## Which versions work together

Your computers don't all need the same version. What both of them can do works,
and nothing has to be connected or approved again after an update. Find your
version along the top to see what that computer can do with your others:

| Between your computers | 0.3.0 | 0.4.0 | 0.4.1 and later |
|---|:-:|:-:|:-:|
| Connect, and stay connected after an update | ✓ | ✓ | ✓ |
| Use each other's AI models | ✓ | ✓ | ✓ |
| Run jobs together | ✓ | ✓ | ✓ |
| Use its apps from another computer | | ✓ | ✓ |
| Keep files on it | | ✓ | ✓ |
| Stays awake while it shares | | ✓ | ✓ |
| Wake it from a computer with 0.4.0 or later | ✓ | ✓ | ✓ |

To run one big AI model on several computers, have 0.4.0 or later on all of
them. Waking also depends on the computer allowing it over the network.

The Mac app offers updates itself. On Windows and Linux, download the new
version and install it over the old one. **Settings › Computers** says when one
of your computers has an older version.

## Connect an app

An app shows a short code, Trace Engine shows the same one, and you approve
it. The app then uses any OpenAI client:

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:47631/v1", api_key="sk-local-…")
```

[`kit/`](kit/README.md) has a ready-made Connect Trace button for SwiftUI,
and the same steps in Python and TypeScript.

**An app with no Connect Trace button?** If it takes an OpenAI-compatible
address and a key, open **Settings › Connected** and choose **Connect another
app**. Name the app, then copy the address and key into it.

## Run a job

Have thousands of files to work through? Give Trace Engine a program and a
folder, and every free computer takes some: search years of papers, clean up
data, or check a pile of logs. The program is your own, built for WebAssembly,
so one build runs on every computer. Apps you allow can do the same.

```sh
trace-engine run search.wasm --each papers/*.txt --out found   # Linux server
```

**Settings › Activity** shows which computer did what, today or as far back as
you like.

![Activity: a week of apps used on other computers, answers and jobs](docs/images/activity.png)

[More about jobs](docs/jobs.md)

## Privacy and security

- Trace Engine takes requests from apps on this computer only, and refuses
  web pages.
- Your computers recognise each other by certificate and talk over an
  encrypted connection on your own network.
- Activity keeps which app used which computer, when, and the names of jobs. It
  stays on this computer until you clear it.
- Prompts, answers and keys are never logged. The last 50 questions your apps
  asked show in Activity, in memory only, until you clear them or Trace
  Engine closes.

It controls the apps that connect through it. The model runtime underneath,
[Ollama](https://ollama.com), has its own local port that other programs on
your computer can use. Found a security problem? [Report it privately](https://github.com/YourTraceApps/trace-engine/security/advisories/new).

## Contributing

Help is welcome, whether that's code or trying it on your hardware.
[ROADMAP.md](ROADMAP.md) says what's next,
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
