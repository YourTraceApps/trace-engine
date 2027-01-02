import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

final class AppDelegate: NSObject, NSApplicationDelegate {
    @MainActor static var state: AppState?

    /// traceengine://try opens Try It. Any other traceengine:// link (apps
    /// send traceengine://connect) just needs the app running and turned on.
    func application(_ application: NSApplication, open urls: [URL]) {
        MainActor.assumeIsolated {
            guard let state = AppDelegate.state else { return }
            // An icon Trace Engine made for an app on another computer.
            for u in urls where ["http", "https"].contains(u.scheme?.lowercased()) { state.everyApp.visit(u) }
            let urls = urls.filter { !["http", "https"].contains($0.scheme?.lowercased()) }
            if !urls.isEmpty, state.isStopped { state.setRunning(true) }
            for u in urls where u.host() == "app" { state.everyApp.open(key: String(u.path(percentEncoded: false).dropFirst())) }
            if urls.contains(where: { $0.host() == "try" }) {
                state.tryWindow.show(state: state, openModels: { state.modelsWindow.show() })
            }
        }
    }

    /// Opening the app again shows its window: a full menu bar, or the notch,
    /// can hide the icon.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        MainActor.assumeIsolated {
            guard let state = AppDelegate.state else { return }
            if !hasVisibleWindows { state.settingsTab = .apps }
            state.showSettings()
        }
        return false
    }

    /// The Dock icon's own menu.
    func applicationDockMenu(_ sender: NSApplication) -> NSMenu? {
        let m = NSMenu()
        m.addItem(withTitle: "Apps and Settings…", action: #selector(showApps), keyEquivalent: "").target = self
        return m
    }

    @objc private func showApps() {
        MainActor.assumeIsolated {
            AppDelegate.state?.settingsTab = .apps
            AppDelegate.state?.showSettings()
        }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        MainActor.assumeIsolated { DockIcon.follow() }
    }

    func applicationWillTerminate(_ notification: Notification) {
        MainActor.assumeIsolated {
            Edition.current.willQuit?()
            AppDelegate.state?.stop()
        }
    }
}

/// Two copies would share one folder and one engine, and look the same in the
/// menu bar. The newer one stays; the same version brings the open one forward.
@MainActor enum OneCopy {
    static func settle() {
        guard let id = Bundle.main.bundleIdentifier, let mine = version(Bundle.main.bundleURL) else { return }
        let others = NSRunningApplication.runningApplications(withBundleIdentifier: id).filter { $0.processIdentifier != getpid() && !$0.isTerminated }
        for o in others {
            guard let url = o.bundleURL else { continue }
            if mine.compare(version(url) ?? "0", options: .numeric) == .orderedDescending {
                o.terminate()
                let until = Date().addingTimeInterval(6)
                while !o.isTerminated, Date() < until { RunLoop.main.run(until: Date().addingTimeInterval(0.1)) }
                if o.isTerminated { continue }
            }
            // Opened again, it shows its window.
            let p = Process()
            p.executableURL = URL(fileURLWithPath: "/usr/bin/open")
            p.arguments = [url.path]
            try? p.run()
            p.waitUntilExit()
            exit(0)
        }
    }

    private static func version(_ app: URL) -> String? {
        guard let i = NSDictionary(contentsOf: app.appending(path: "Contents/Info.plist")), let v = i["CFBundleShortVersionString"] as? String else { return nil }
        return v + "." + (i["CFBundleVersion"] as? String ?? "0")
    }
}

/// Trace Engine is in the Dock while it has a window open, so a window behind
/// another can be found when the menu bar has no room for the icon.
@MainActor enum DockIcon {
    static func follow() {
        for n in [NSWindow.didBecomeKeyNotification, NSWindow.willCloseNotification] {
            NotificationCenter.default.addObserver(forName: n, object: nil, queue: .main) { _ in
                // Once the window that is closing has gone.
                DispatchQueue.main.async { MainActor.assumeIsolated { update() } }
            }
        }
    }

    static func update() {
        let open = NSApp.windows.contains { ($0.isVisible || $0.isMiniaturized) && $0.styleMask.contains(.titled) && $0.canBecomeMain }
        let policy: NSApplication.ActivationPolicy = open ? .regular : .accessory
        if NSApp.activationPolicy() != policy { NSApp.setActivationPolicy(policy) }
    }
}

/// The menu-bar app. The executable calls TraceEngineApp.main(); an edition
/// built on it sets Edition.current first.
public struct TraceEngineApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @State private var state: AppState
    private let updates = Updates()

    public init() {
        OneCopy.settle()
        let s = AppState()
        _state = State(initialValue: s)
        AppDelegate.state = s
        NSApplication.shared.setActivationPolicy(.accessory) // menu bar only, no Dock icon
        Edition.current.started?(s.client, s.computers)
        s.start()
    }

    public var body: some Scene {
        MenuBarExtra {
            MenuRoot(state: state, updates: updates)
        } label: {
            MenuIcon(state: state)
        }
        .menuBarExtraStyle(.window)

        Settings {
            SettingsView(state: state)
        }
    }
}

private struct MenuIcon: View {
    let state: AppState
    @Environment(\.openSettings) private var openSettings

    var body: some View {
        Group {
            if let glyph = Artwork.menuBarGlyph {
                Image(nsImage: glyph)
            } else {
                Image(systemName: "circle.dashed")
            }
            // A build made to try things, beside the installed one.
            if Bundle.main.bundleIdentifier?.hasSuffix(".preview") == true { Text("Preview") }
        }
        .onAppear {
            state.showSettings = {
                NSApp.activate()
                openSettings()
            }
        }
    }
}

/// The menu, with access to SwiftUI's openSettings.
private struct MenuRoot: View {
    @Bindable var state: AppState
    let updates: Updates
    @Environment(\.openSettings) private var openSettings

    var body: some View {
        MenuView(content: state.menuContent, actions: {
            var a = MenuActions(
                setRunning: { state.setRunning($0) },
                chooseModel: { state.chooseModel($0) },
                getModels: { show(.models) },
                remove: { state.remove($0) },
                setup: { show(.computers) },
                quit: { NSApp.terminate(nil) })
            a.showComputers = { show(.computers) }
            a.showJobs = { show(.activity) }
            a.showApps = { show(.apps) }
            a.openMoved = { state.everyApp.open(key: $0) }
            a.cancelDownload = { state.downloads.cancel() }
            a.chooseOnline = { state.chooseOnline($0) }
            a.setUpOnline = { show(.models) }
            a.pauseSharing = { state.setSharingPaused(true) }
            a.resumeSharing = { state.setSharingPaused(false) }
            a.setOpensAtLogin = { state.setOpensAtLogin($0) }
            a.checkForUpdates = updates.check
            return a
        }())
    }

    private func show(_ tab: SettingsTab) {
        state.settingsTab = tab
        NSApp.activate()
        openSettings()
    }
}
