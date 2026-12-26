# Extension points

Trace Engine is complete without anything added to it. It also has a small
set of points where a separate edition can attach more: the paid office
edition is built this way, in its own repository. This page says what the
points are, so that someone reading the code knows why they are there and
what must stay true of them.

Without an extension every hook does nothing, and this repository builds,
runs and passes its tests. No feature here is switched off waiting for one:
the code for what an extension adds is not in this repository.

## How an edition attaches

An edition is another Go module that imports this one and has its own
`main` packages. Each registers its extension, then calls the same entry
point this repository's commands call:

    func main() {
        oserver.Register()                       // the edition's own package
        os.Exit(gatewaycmd.Run(os.Args[1:], os.Stderr))
    }

This module's packages are under `internal/`, so Go only lets a module
whose path begins with this module's path import them (for a module named
`aigate`, one named `aigate/office`, built with a `replace` to a checkout
of this repository). That is deliberate: the hooks are for an edition built
together with this code, not a public API with a promise of stability.

## The hooks

| Package | Register with | What an extension can do |
|---|---|---|
| `internal/store` | `store.Register(store.Tables{...})` | Keep more tables in the same database file, emptied when the computer leaves its pool. |
| `internal/pool` | `pool.Register(func(*pool.Node) pool.Extension)` | Decide which members and phones are allowed, refuse changes, pause, add fields to status, welcome and phone replies, serve more pool routes, pair in a way of its own. See `extension.go`; `extension_api.go` is what the node exposes to it. |
| `internal/server` | `server.Register(server.Extension{...})` | Add admin routes, name who sets the rules, add to the pool's state, say which model is in use. |
| `internal/rules` | `rules.Source` | Give rules a second layer that overrides the computer's own. |
| `internal/desktopui` | `desktopui.Register(desktopui.Extension{...})` | Add a script, bound functions and windows to the Windows and Linux app. The Computers tab calls `window.teExt` hooks (listed at the top of `web/app.js`). |
| Mac app | `Edition.current` (`TraceEngineShell`) | Add sections and rows to Settings › Computers, and run something at start and quit. |

Fields an extension adds to the wire (`pool.Extra`) are carried in place
and ignored by computers without the extension, so a pool of mixed
editions keeps working.

`internal/pool/fortest.go` and `internal/server/fortest.go` export a few
setters used only by tests in an edition's module (shorter waits, a fixed
port).

## What must stay true

- With nothing registered, behaviour is exactly this repository's own.
- A hook never weakens a check the core makes: an extension can refuse
  more, not allow what the core refuses.
- The core never names what an extension is for. If a change here needs to
  know about a business, an admin or an invite, it belongs in the edition.
