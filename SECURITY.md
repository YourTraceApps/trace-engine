# Security

## Reporting a problem

Please report security problems privately, not in a public issue. Use
**Report a vulnerability** under this repository's Security tab (GitHub's
private vulnerability reporting). Say what you found, how to reproduce it,
and which version or commit you used.

You will get an answer saying the report was received. Please give us a
reasonable time to fix a problem before you publish it.

## What Trace Engine protects

- The gateway listens on `127.0.0.1` only and refuses requests that come
  from a web page.
- An app gets a key only after the person approves it in Trace Engine's own
  window. Keys are stored hashed and can be revoked.
- Computers in a pool recognise each other by pinned certificate, after the
  person confirms a matching code on both. They talk over TLS 1.3. The pool
  port is open only while pairing or while the computer is in a pool.
- A phone gets its own key after a code is confirmed on the computer, and
  any computer in the pool can remove it.
- A computer's sharing rules are checked before a question's text is read.
- Nothing passing through is logged.

## What it does not protect

- **It is not a sandbox.** The model runtime (Ollama) has no authentication
  on its own port, so a program already running on the same computer can
  call it directly. Malware on your computer is outside what Trace Engine
  can stop.
- **Other accounts on the same computer** can reach `127.0.0.1` too. The
  admin routes need a secret that only the person's own account can read,
  and apps need a key; the model runtime's own port needs neither.
- **Online models.** Scrubbing personal details before a question goes
  online reduces what leaves the computer; it is not a guarantee, which is
  why each question is shown for approval first.
- **Computers you pair are trusted with the questions sent to them.**
  Pair only computers you own.

## Supported versions

Fixes go into the latest release and the main branch.
