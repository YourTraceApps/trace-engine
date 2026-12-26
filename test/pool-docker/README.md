# Pairing across systems

Tests that computers on different systems pair: same code on both screens,
both sides confirm, each lists the other, and they talk over the encrypted
connection.

| Script | Pairs | How they find each other |
|---|---|---|
| `./run.sh` | Linux ARM ↔ Linux Intel (emulated), both ways | For real, on a shared Docker network |
| `./mac.sh` | This Mac ↔ Linux ARM, both ways | Address handed over (see below) |
| `ARCH=amd64 ./mac.sh` | This Mac ↔ Linux Intel, both ways | Address handed over |
| `./pool4.sh` | A four-computer pool (2 ARM, 2 Intel), joining through different members; expects all 6 pairs | For real, on a shared Docker network |
| `./route4.sh` | The same four computers, then routing: who answers, busy, a computer stopping mid-answer, removing a member | For real, on a shared Docker network |
| `./rules4.sh` | The same four computers, then sharing rules: sharing off, pause and resume, a memory cap, background download of the model in use | For real, on a shared Docker network |
| `./combine2.sh` | Three Linux ARM computers run a real model none of them can hold alone, with the real combining helpers; one leaves mid-answer, then another | For real, on a shared Docker network |

Each Linux container runs two programs: the gateway and `fakeollama/`, a
stand-in for Ollama on `127.0.0.1:11434` (one model, `tiny:1b`; every answer
says "answered by {hostname}"). `SLOW=1` makes each of an answer's 10 chunks
take 500 ms; a request containing `[slow]` is slowed the same way. `start.sh`
starts both. `MODELS` (comma separated, default `tiny:1b`, empty for none) sets
the installed models and `MODEL_GB` the size each reports. `POST /api/pull` of
a model that isn't installed streams Ollama-style progress for 2 s, then
installs it, so it appears in `/api/tags`. `compose4.yml` passes `MODEL_GB` and
`MODELS_A` to `MODELS_D` through to the containers.

`route4.sh` checks, with an app key each computer makes for itself (device
flow): each computer answers its own question when all are idle; a busy
computer's next question goes to another one; stopping the computer that is
answering ends the stream with "{name} went to sleep. Ask again." and `[DONE]`;
a removed member disappears from the others' lists within about 15 s (three heartbeats, polled) and
forgets the pool. It prints PASS or FAIL for each check and exits non-zero on
any FAIL.

`rules4.sh` reads the Docker VM's memory and has every model report a size
whose need (size x 1.2 + 1 GB) is half of it, so the model fits at the default
75% cap and not at 25% (it stops early if the VM is too small for that), and
gives only office-a `small:2b`. Every "does not answer" check has a control: the
same computer answers when the rule lets it. Office-a is kept busy with a
`[slow]` request so its questions go to another computer, and it asks 5
questions each time. It checks: Linux containers have no session (`idle_known`
and `laptop` both false, so they share with the desktop defaults); sharing off,
pause and resume (answers again within 10 s); a 25% cap takes office-d out
because the model doesn't fit it; and changing the model in use to `small:2b`
makes office-b and office-c (where it fits) download it within 60 s, while
office-d (25% cap) never shows a download and still lacks it 40 s later. It
prints PASS or FAIL for each check and exits non-zero on any FAIL.

`phones4.sh` (own compose project `phones4`) pairs the four computers, then a
fifth container, `phone`, runs `phoneclient`: a stand-in for the Trace Chat app
that follows the phone wire contract and imports nothing from `internal/`.
`phoneclient pair <url> <name> <file>` prints the code and waits for the
computer to allow it; `hello` and `ask [--member name] <file> ...` try each saved
computer in turn (connect failure, timeout or 503 `waking_up` goes on to the
next; 401 stops) and print `HELLO from ...`, `ANSWER: ...` or
`ERROR <status> <code>: <message>`. It checks: office-c opens phone pairing and
the URL from `GET /admin/pool` has the contract's shape; the phone and office-c
show the same code; allowing a wrong code is refused (409 `code_changed`); the
phone pairs once the right code is allowed; all four computers list it; it is
answered ("answered by office-x"); with office-c stopped it is still answered
by another member; after office-a removes it, all four computers answer it with
401 `phone_removed` within 15 s; a URL with a wrong fingerprint fails on the
certificate pin before anything is sent (office-c's pairing is untouched and
the right URL still pairs a second phone). The Dockerfile also builds
`phoneclient`, so every script builds it. It prints PASS or FAIL for each check
and exits non-zero on any FAIL.

`combine2.sh` (own compose project `combine2`, `compose-combine.yml`) runs
three ARM computers, each started with `--memory-gb 1.2` (a testing flag that
can only lower the memory the gateway reports, refused unless
`TRACE_TEST_FLAGS=1`, which `compose-combine.yml` sets) and a 90% cap, so each lets the pool use 1.08 GB.
The model in use is `tinymodel:latest`, the real SmolLM2-360M-Instruct Q8_0
(0.39 GB, so it needs 1.46 GB): it fits none of them, and two together. Its
file is mounted into each computer's Ollama-style models folder
(`OLLAMA_MODELS=/models`, see `tinymodel/README.md`), where fakeollama lists it
with its real size and the gateway finds it for llama-server. `tiny:1b`
reports 50 MB, so it fits one computer and is the fallback. The helpers
(`llama-server`, `ggml-rpc-server`) are the Linux bundle's, from
`build/llamacpp-linux-arm64-<tag>` (built once by `./scripts/build-desktop.sh`
from the commit `packaging/llamacpp.sums` pins); the script checks each
computer's `llama-server --version` names that commit. `Dockerfile.linux` copies
them from `bin/llama/<arch>/` into `llama/` beside the gateway, as the bundle
has them; the other scripts leave that folder empty, so their computers have
no helpers. The model file comes from `TINY_GGUF`, or is downloaded once into
`TINY_DIR` (default `build/tinymodel`), and its SHA-256 is checked either way.

It checks: `GET /admin/pool/where` says `together`; computer-a's question gets
real text and `last_answer.by` is "Your computers together" (and the words a
second are measured); in every container `ss -ltn` shows the helpers and the
model server on 127.0.0.1 only and nothing but the gateway's 47632 on all
addresses (Docker's own name server on 127.0.0.11 aside); the model server's
whole per-run key appears in no model server log, helper log or gateway log
(each checked to be there and not empty), nor on its command line; the helper's log shows
the host's connections; the host, with no graphics card, runs a helper of its
own, and both helpers hold part of the model; stopping the helper mid-answer
ends the stream with "{name} stopped helping with this answer. Ask again." and
one `[DONE]`, and the next answer comes from the two computers left; stopping
one of those too puts the fallback note in `GET /admin/pool` and the question is
answered with `tiny:1b`. It prints PASS or FAIL for each check and exits
non-zero on any FAIL.

Docker Desktop keeps containers on a hidden network, so a Mac and a container
can't find each other by name. `mac.sh` gives the approving side the joining
computer's address instead (`approver/`). Everything after that is the real
thing: the joining side is the real gateway on each system.

**Windows isn't covered here.** `Dockerfile.windows` runs the Windows build
under Wine. Docker Desktop's Intel emulator can't run Wine, and ARM Wine hangs
in its first-run setup. Test Windows on a real PC or in a Windows VM (UTM or
Parallels) on the same network. That is also the only way to test Windows'
firewall prompt and its own device-finding service.

Last run (5 Dec 2026), all passed:

- Linux ARM ↔ Linux Intel, both ways.
- Mac ↔ Linux ARM, both ways.
- Mac ↔ Linux Intel, both ways.

Four-computer pool (5 December 2026):

- `./pool4.sh`: 6 of 6 pairs know each other both ways.
- `./route4.sh`: all checks passed (own answers, busy, mid-answer stop, removal).
- `./mac.sh` and `ARCH=amd64 ./mac.sh`: both passed with fakeollama running
  beside the gateway.

Sharing rules (5 December 2026):

- `./rules4.sh`: all checks passed (baseline, sharing off, pause and resume,
  memory cap, background download).
- Windows (idle 3 minutes shows "Sharing now" on the Mac's row, mouse move shows
  "In use" within 5 s, full-screen video while idle shows "In use"): not yet
  run; needs a Windows PC or VM paired with a Mac.

Phones (6 December 2026):

- `./phones4.sh`: all 34 checks passed (pairing with matching codes, wrong
  allow refused, answered, answered with office-c stopped, `phone_removed`
  from all four computers within 15 s of removal, wrong fingerprint refused).
- `./pool4.sh`, `./route4.sh` (25 checks), `./rules4.sh` (32 checks): still
  passing.

Combining (10 December 2026):

- `./combine2.sh`: all 40 checks passed. tinymodel ran on two of the three
  computers together at about 24 words a second (28 tokens/s, CPU only); the
  helper's stop ended the answer with "{name} stopped helping with this
  answer. Ask again.", the two computers left answered next, and with one
  left the fallback note appeared and `tiny:1b` answered.
- `./pool4.sh` (6 of 6 pairs), `./route4.sh`, `./rules4.sh`, `./phones4.sh`:
  still passing with the helpers folder empty.
