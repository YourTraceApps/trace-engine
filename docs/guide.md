# Using Trace Engine

Everything beyond the first ten minutes. New here? Start with the
[README](../README.md).

- [Connect your computers](#connect-your-computers)
- [Ways to set it up](#ways-to-set-it-up)
- [A Linux server](#a-linux-server)
- [Run an app on another computer](#run-an-app-on-another-computer)
- [Keep files on another computer](#keep-files-on-another-computer)
- [Use AI models](#use-ai-models)
- [Split one big AI model](#split-one-big-ai-model)
- [What it keeps](#what-it-keeps)
- [Which versions work together](#which-versions-work-together)

## Connect your computers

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
| Your own apps to use it | Add the [Connect Trace button](../kit/README.md). |

## A Linux server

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

## Run an app on another computer

Open **Settings › Apps** and choose a computer beside the app. From then on it
opens there, from its usual icon, with its window on yours. Apps run on a Mac
or a Linux computer, a server with no screen included, and a Linux one can add
the app for you. An app starts fresh there, so sign in to it once.

On a Mac that runs apps for the others, turn on **Let my other computers use
this Mac's apps** there first. Your other computers can then open any app on it,
a terminal included, and use it as you would, so connect only computers you own.

![Apps: Blender and Xcode on a Mac mini, Firefox, LibreOffice and Obsidian on a home server, all opened from this Mac](images/apps.png)

## Keep files on another computer

Each computer can offer one folder, and the others open it like a drive: in the
Mac app, **Settings › Computers › Storage**. On a server, run
`trace-engine storage on`, or `trace-engine storage on <folder>` to choose
where. It is off until you turn it on, or add a server with **Add a Server**,
which turns on its apps and storage for you. Nothing outside the folder can be
reached. A deleted file stays in `.trace-deleted` there for 30 days, and so does
the old copy when you save over one that is more than ten minutes old.
This is a place to keep files, not a backup: each is on one computer only.

## Use AI models

Setup recommends a model for your memory. You can change it at any time in
**Settings › AI Models**, which lists the models on this computer and on your
others. Each question goes to the best computer that's free. If the only computer
with a model is away, the closest model on this one answers, and Trace Engine
tries to wake the other for next time.

**Room** is how much a model can take in at once: long messages, files and an
app's instructions. Automatic gives each model as much as suits this computer's
memory, from 16,384 tokens up to 65,536 (a thousand tokens is about 750 words).
You can choose another size for any model. Coding tools get 65,536 on
Automatic. Each computer has its own setting, and a long question goes to one
with room for it. While a computer shares, Automatic also stays within its
**Use at most** setting. A model split between computers has 16,384.

One computer can also use its storage to run a model larger than its memory.

Online models are off until you add your own key. Personal details are swapped
out, and you see each question before it goes.

![AI Models: models on this Mac and on three other computers](images/models.png)

## Split one big AI model

A model that is too big for any one of your computers can run on up to four of
them together. Each holds a part, in proportion to the memory it shares, and
they answer as one. A model that fits on one computer runs there.

Turn on **Run big AI models together** under **Settings › Computers** on each
computer that takes part, then choose the model. It starts a helper program
your other computers can reach, so connect only computers you trust. It is
marked Beta when the computers differ in system or chip.
[How it works](how-it-works.md#how-combining-works).

## What it keeps

**Settings › Activity** shows which computer did what, today or as far back as
you like: which app used which computer, when, and the names of jobs. It stays
on this computer until you clear it.

The last 50 questions your apps asked show there too. They are kept in memory
only, until you clear them or Trace Engine closes.

Trace Engine takes requests from apps on this computer only, and refuses web
pages.

![Activity: a week of apps used on other computers, answers and jobs](images/activity.png)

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
