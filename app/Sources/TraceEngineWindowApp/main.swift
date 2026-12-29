import AppKit
import TraceEngineCore
import TraceEngineWindows

// One app that runs on another computer, as an app of its own here: its name
// and icon in the Dock, in Command-Tab and in the menu bar. Trace Engine makes
// a small bundle around this program for each (see WindowApp), which says in
// its Info.plist what to show.

@MainActor
final class Delegate: NSObject, NSApplicationDelegate {
    private let about: WindowApp.About
    private var session: AppSession?
    private var waiting: [URL] = []
    private var leaving = false, came = false

    init(_ about: WindowApp.About) { self.about = about }

    func applicationDidFinishLaunching(_: Notification) {
        let state = StateFolder(url: URL(filePath: about.state))
        guard let rf = state.runFile(), let secret = state.adminSecret(), let port = UInt16(exactly: rf.port), state.gatewayRunning() else {
            return end("Trace Engine isn’t running. Open it, then open \(about.name) again.")
        }
        let icon = Bundle.main.url(forResource: "icon", withExtension: "png").flatMap { try? Data(contentsOf: $0) }
        if let i = icon.flatMap(NSImage.init(data:)) { NSApp.applicationIconImage = i }
        let s = AppSession(engine: Engine(port: port, secret: secret), computer: about.computer, named: about.computerName, app: RemoteApp(id: about.app, name: about.name, icon: icon))
        session = s
        s.opened = { [weak self] in self?.came = true; self?.about.say(.init(pid: getpid(), shown: true)) }
        s.ended = { [weak self] why in self?.end(why) }
        waiting.forEach(s.visit); waiting = []
    }

    func application(_: NSApplication, open urls: [URL]) {
        for u in urls { if let session { session.visit(u) } else { waiting.append(u) } }
    }
    func applicationShouldHandleReopen(_: NSApplication, hasVisibleWindows _: Bool) -> Bool { session?.show(); return false }

    /// The app over there may ask about unsaved work first. Asked again, or
    /// without an answer, only this window goes and the app stays open there.
    func applicationShouldTerminate(_: NSApplication) -> NSApplication.TerminateReply {
        guard let session, !leaving else { return .terminateNow }
        leaving = true
        session.close()
        DispatchQueue.main.asyncAfter(deadline: .now() + 5) { NSApp.reply(toApplicationShouldTerminate: true) }
        return .terminateLater
    }

    private func end(_ why: String?) {
        session = nil
        about.say(.init(pid: getpid(), shown: came, why: why))
        if leaving { return NSApp.reply(toApplicationShouldTerminate: true) }
        // Before its window came, Trace Engine opens the one on this Mac
        // instead, if there is one.
        if let why, StateFolder(url: URL(filePath: about.state)).gatewayRunning() || !came {
            let a = NSAlert(); a.messageText = why; NSApp.activate(); a.runModal()
        }
        exit(0)
    }
}

guard let about = WindowApp.About.mine else { exit(1) }
let app = NSApplication.shared
app.setActivationPolicy(.regular)
let bar = NSMenu(), item = NSMenuItem(), menu = NSMenu()
menu.addItem(withTitle: "Hide \(about.name)", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
menu.addItem(withTitle: "Quit \(about.name)", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
item.submenu = menu; bar.addItem(item)
let windowItem = NSMenuItem(), windows = NSMenu(title: "Window")
windows.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
windowItem.submenu = windows; bar.addItem(windowItem)
app.mainMenu = bar; app.windowsMenu = windows
let delegate = MainActor.assumeIsolated { Delegate(about) }
app.delegate = delegate
app.run()
