# Where Trace Engine is going

A computer's hardware used to be fixed on the day you bought it. The aim of
Trace Engine is to change that: plug in a Mac mini, an old PC or a Linux
server, and what your own computer can do grows. Running AI models was the
first example. Using whole apps on another computer is the biggest so far.

```mermaid
%%{init: {'theme': 'base', 'themeVariables': {'cScale0': '#5c7a63', 'cScaleLabel0': '#ffffff', 'cScale1': '#b8743f', 'cScaleLabel1': '#ffffff', 'cScale2': '#1d2a3f', 'cScaleLabel2': '#ffffff', 'cScale3': '#6d7688', 'cScaleLabel3': '#ffffff'}}}%%
timeline
    0.3.0 : Connect your computers : AI models on any of them : Shared jobs
    0.4.0 : Whole apps on another computer : Storage : Add a server over SSH
    Next : Away from home : Easier ways to add a computer : Dictation and calls
    Later : Services on a server : Copies of your files : More connected apps
```

Open a version to see what is in it.

<details open>
<summary><b>0.4.0 · Use whole apps on your other computers</b></summary>
<br>

| | |
|---|---|
| **Apps** | Choose which computer each app runs on. Its window opens on yours, with sound, copy and paste. |
| **Adding apps** | From a Linux computer's app store, a maker's download link, or a website in a window of its own. |
| **Browsers** | Bring your Firefox logins, and open the links you click in a browser on another computer (Mac). |
| **Storage** | Keep files in a folder on another computer, and open it like a drive. |
| **Servers** | Add a Linux server from your own computer, over SSH. |

[Everything in 0.4.0](CHANGELOG.md#040) · [Download](https://github.com/YourTraceApps/trace-engine/releases/latest)

</details>

<details>
<summary><b>0.3.0 · Connect the computers you own</b> · 27 December 2026</summary>
<br>

| | |
|---|---|
| **Computers** | Connect Mac, Windows and Linux with one click and a code, and see what they add up to. |
| **AI models** | Run them on any of your computers, or one large model across up to four. |
| **Jobs** | Share work with many files between whichever computers are free. |
| **Connect Trace** | One button lets an app use all of it. |

[Everything in 0.3.0](CHANGELOG.md#030) · [Release](https://github.com/YourTraceApps/trace-engine/releases/tag/v0.3.0)

</details>

## Working on next

<details>
<summary><b>Away from home</b> · use your Mac mini from campus or a café</summary>
<br>

Your computers find each other on your own network today. Next is reaching
them from anywhere, free, with a network of your own such as Tailscale. After
that, a relay we host for people who would rather not set one up.
[Help with this](IDEAS.md)

</details>

<details>
<summary><b>Easier ways to add a computer</b> · a Mac mini or PC with nothing plugged into it</summary>
<br>

Adding a Linux server takes one login. A Mac mini or a Windows PC should be as
easy, without a screen or keyboard on it.

</details>

<details>
<summary><b>Apps that do more than show a window</b> · started, and open to contributors</summary>
<br>

Dictation has to hear you and type into the app you are in. Calls need your
microphone and camera. [Handy](https://handy.computer) is the first to work this
way, on the [`app-support`](https://github.com/YourTraceApps/trace-engine/tree/app-support)
branch. [Ask for an app, or add one](https://github.com/YourTraceApps/trace-engine/issues/7)

</details>

## After that

<details>
<summary><b>Services on a Linux server</b></summary>
<br>

Start something like a media server or a database there, and open it from your
laptop as if it were on it.

</details>

<details>
<summary><b>More from storage</b></summary>
<br>

Copies on more than one computer, so losing one loses nothing.

</details>

<details>
<summary><b>More apps with Connect Trace</b></summary>
<br>

An app with the button can share its big work by itself, such as reading
thousands of papers, so you have nothing to set up.

</details>

Plans can change. What people try and report shapes the order.

## How it works, in one line

An app runs on one computer at a time, with that computer's memory. So Trace
Engine opens things on the right computer, shares out work that splits into
pieces, and gives apps a simple way to ask for help.

## Have a say

[Suggest something](https://github.com/YourTraceApps/trace-engine/issues/new/choose),
or pick a place to start in [IDEAS.md](IDEAS.md).
