# Security Policy

## Supported versions

| Version | Supported |
| ------- | --------- |
| 0.4.x | Yes. Fixes go into the newest one, so please keep up to date |
| 0.3.0 | No. It has security problems that were fixed in 0.4.0, so please update |

The newest version is always on the
[releases page](https://github.com/YourTraceApps/trace-engine/releases/latest).
Update every computer you've connected. They stay connected when you do.

## Reporting a vulnerability

Please don't open a public issue.
[Report it privately](https://github.com/YourTraceApps/trace-engine/security/advisories/new)
instead. Only you and the maintainers can see the report.

It helps to include:

- the version of Trace Engine, and whether it's on Mac, Windows or Linux
- what someone could do with the problem
- the steps to make it happen

Please leave out real keys, prompts and personal files.

## What happens next

Trace Engine is looked after by a very small team. We aim to reply within a
week, and to tell you whether we can reproduce the problem and what we plan to
do. If we fix it, we'll publish the details with the release and credit you,
unless you'd rather we didn't. If we decide it isn't a security problem, we'll
explain why.

Please give us a reasonable chance to release a fix before you share the
details publicly.

## Good to know

- Connect only computers you own. If a computer shares its apps, your other
  computers can use any app on it, and that includes a terminal.
- **Run big AI models together** starts a helper program that your other
  computers can reach. It's off until you turn it on, so use it only with
  computers you trust.
- The AI models run on [Ollama](https://ollama.com), which is a separate
  project. Please report problems in Ollama itself to them.
