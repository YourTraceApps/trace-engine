# Add the Connect Trace button to your app

Trace Engine connects a person's own computers and lets the apps they approve
use them: to run jobs and to use AI models. Your app asks once, the user
approves in Trace Engine's own window, and you get an OpenAI-compatible
address and a key. Nothing is pasted, and you run no servers. The work stays
on the user's own computers unless they choose an online model themselves.

This guide is for desktop apps and scripts on macOS, Windows and Linux. Websites cannot connect:
Trace Engine refuses any request that comes from a web page.

Does your app already take an OpenAI-compatible address and key? Then it works
with no new code: people open **Settings › Connected › Connect another app** in
Trace Engine, name your app, and paste the address and key it gives them. The
button below saves them that step.

## What the user sees

1. They click **Connect Trace** in your app.
2. Your app shows a short code, for example `TULIP-42`.
3. A Trace Engine window comes forward: "*Your App* wants to use Trace
   Engine", with the same code, and **Deny** and **Approve**.
4. They click **Approve**. Your app is connected.

Later they can remove your app in Trace Engine's Settings. Your next
request then gets `401`.

## The quickest way: a Mac app in SwiftUI

Copy `swift/TraceConnect.swift` into your app and add the button:

```swift
TraceConnectButton(appName: "My App") { connection in
    save(connection.baseURL, connection.key)   // use with any OpenAI client
}
```

That is all. It looks like a standard macOS button with the Trace loop,
so it sits naturally beside your other buttons, in light and dark mode.
The button opens Trace Engine if it is not running, shows the
code while the user approves, then shows "Connected · runs on your
own computers". If Trace Engine isn't installed, it opens the download page and keeps
waiting: once the person installs it, the button carries on by itself, with
no second click. Errors appear under it in words the user can act on.

Make it yours:

| You want | Write |
|---|---|
| Trace's own navy button, for a sign-in style screen | `.traceConnectStyle(.filled)` |
| A quiet outline | `.traceConnectStyle(.outline)` |
| Mark and words only, for a toolbar | `.traceConnectStyle(.compact)` |
| Different words | `TraceConnectButton(appName:, title: "Use my computers") { … }` |
| "Reconnect" when you already hold a key | `TraceConnectButton(appName:, isConnected: true) { … }` |
| Your own design entirely | `TraceConnectButton(appName:, onConnect:) { phase in … }` and draw each `TraceConnectPhase`: `.idle`, `.opening`, `.installing`, `.waiting(code:)`, `.connected`, `.failed(message:)` |
| The Trace mark in your own views | `TraceMark().stroke(style: StrokeStyle(lineWidth: 2, lineCap: .round))` |

## Other languages: copy one file

Each file has one function that runs the whole flow and returns a base URL
and a key. None has dependencies.

| Language | File | Call |
|---|---|---|
| Python 3 | `python/trace_connect.py` | `base_url, key = connect("My App", on_code=show, on_status=note)` |
| TypeScript (Node 18+, Electron main) | `typescript/traceConnect.ts` | `const { baseURL, key } = await connect("My App", show, note)` |
| Swift (macOS 14+), without the button | `swift/TraceConnect.swift` | `let c = try await TraceConnect.connect(appName: "My App") { show($0) }` |

`show` receives the code to display while the user approves. `note`
(optional) receives a line to show while Trace Engine opens, or while the
person installs it: if it isn't installed, the download page opens and the
call keeps waiting for up to 15 minutes, then connects by itself. This works
the same on macOS, Windows and Linux. Connecting fails with an error whose
message you can show as it is: Trace Engine still not installed, request
denied, or nobody approved in time (5 minutes).

`examples/chat.py` connects, then streams one answer. Run it with
`python3 examples/chat.py "your question"` from this folder.

## After connecting

- **Use any OpenAI client.** Set its base URL and API key to the ones you
  got. `POST /chat/completions` (streaming and tools included),
  `POST /responses` and `GET /models` work, and `POST /messages` for
  clients made for Anthropic's API.
- **Use the model name `default`** to get whichever model the user chose, so
  your app needs no model picker.
- **Run jobs** with the same address and key, once the user allows it for
  your app under Settings › Apps. See [jobs](../docs/jobs.md#from-an-app).
- **Store the key** where secrets belong: the Keychain in a Mac app,
  `safeStorage` in Electron. It is shown once and cannot be fetched again.
- **On `401`**, the user removed your app. Delete the key and show the
  button again.
- **On `503`**, the AI engine is not ready. The error message says what to do; show
  it.
- **Streams carry usage.** Trace Engine asks for token counts on every
  stream, so the last chunk before `[DONE]` has `usage` and empty `choices`.
  Most clients ignore it.

## The button

Use the words **Connect Trace**. `button/` has a simple graphic for light
and dark backgrounds; a plain button in your own style with the same words
is just as good. Once connected, say where the AI runs, for example
"Connected to Trace · on this Mac".

## The flow as plain HTTP

For languages the files do not cover. Every request goes to
`http://127.0.0.1:<port>`, and must not carry `Origin` or `Sec-Fetch-Site`
headers (only browsers send them).

**1. Find the port.** Read `gateway.json` in Trace Engine's folder:

| System | Folder |
|---|---|
| macOS | `~/Library/Application Support/TraceEngine` |
| Windows | `%APPDATA%\TraceEngine` |
| Linux | `$XDG_CONFIG_HOME/TraceEngine`, usually `~/.config/TraceEngine` |


```json
{"port": 47631, "pid": 1234, "version": "0.1.0"}
```

If it is missing, or nothing answers on that port (a crash can leave the file
behind), Trace Engine is not running. Open the link
`traceengine://connect` (macOS: `open`; Windows: `rundll32
url.dll,FileProtocolHandler`; Linux: `xdg-open`) and check again for up to 20
seconds. Trace Engine registers that link on every system when it first runs.
If nothing handles the link, it is not installed: open
`https://www.yourtraceapp.com/engine/` and keep checking
while the person installs it, then carry on.

**2. Ask.**

```http
POST /oauth/device_authorization
Content-Type: application/json

{"client_name": "My App"}
```

```json
{"device_code": "<secret>", "user_code": "TULIP-42", "expires_in": 300, "interval": 1}
```

`client_name` is 1 to 64 printable characters; it is what the user sees.
Show `user_code`. Keep `device_code` to yourself.

**3. Wait for the answer.**

```http
POST /oauth/token
Content-Type: application/json

{"grant_type": "urn:ietf:params:oauth:grant-type:device_code", "device_code": "<secret>"}
```

Trace Engine holds this request open for up to 10 seconds while it waits.
Repeat it until you get one of:

| Status | Body | Do |
|---|---|---|
| 200 | `{"access_token": "sk-local-…", "token_type": "Bearer", "base_url": "http://127.0.0.1:47631/v1"}` | Done |
| 400 | `{"error": "authorization_pending"}` | Ask again |
| 400 | `{"error": "slow_down"}` | Wait one second longer between requests |
| 400 | `{"error": "access_denied"}` | The user said no |
| 400 | `{"error": "expired_token"}` | Five minutes passed; start again |
| 400 | `{"error": "invalid_grant"}` | Unknown code, or the key was already collected |

A `device_code` gives a key once.

**4. Use it.** `Authorization: Bearer <access_token>` on requests to
`base_url`.

## Licence

Everything in `kit/` is Apache-2.0, so it can go into apps under other
licences, GPL included.
