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
  port (47632) is open while the computer can be found on the network, which
  is whenever the app is running unless **Let other computers find this
  one** is off, and while it is in a pool.
- A phone gets its own key after a code is confirmed on the computer, and
  any computer in the pool can remove it.
- A computer's sharing rules are checked before a question's text is read.
- Nothing passing through is logged. Activity keeps counts of answers by app and
  computer, and the names and sizes of jobs, in the state file on this
  computer until its owner clears it. The last 50 questions from apps on this
  computer are held in memory for its owner to see, and are gone when Trace
  Engine closes. What phones ask isn't shown.

## Sharing apps and files

Both are off until a computer's owner turns them on. **Add a Server** and
`trace-engine add` turn them on for the server being added.

- **Apps.** A computer in your group can open any app on one that shares its
  apps, a terminal included, and use it as you would. Treat it as giving that
  computer your account. A Mac passes clicks and keys on as if they were typed
  on it. A Linux computer can also be asked to add an app from its app store or
  from a download link, and runs what it is given.
- **Copy and paste.** While an app's window is open, what is copied on the
  computer it runs on goes to yours, and what you copied goes to it when you
  come to the window. Text a password manager marks as secret is left out.
- **Logins.** Firefox logins go to another computer only when you choose
  **Bring Your Logins**, over the same encrypted connection.
- **Storage.** The others can read and change what is in the one folder you
  share, and nothing outside it, links included. Requests are not logged.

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
- **Computers you connect are trusted.** They receive the questions and job
  files sent to them, they can add more computers and phones to your group,
  and they can change the AI model you share, which your computer may then
  download. Jobs they send run sealed off from your files and the network.
  Where you share apps, they can do what you can on that computer.
  Connect only computers you own, and turn off being found on networks you
  don't trust.

## Supported versions

Fixes go into the latest release and the main branch.
