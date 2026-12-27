import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

final class AppDelegate: NSObject, NSApplicationDelegate {
    @MainActor static var state: AppState?

    /// traceengine://try opens Try It. Any other traceengine:// link (apps
    /// send traceengine://connect) just needs the app running, which it now is.
    func application(_ application: NSApplication, open urls: [URL]) {
        MainActor.assumeIsolated {
            guard let state = AppDelegate.state else { return }
            if urls.contains(where: { $0.host() == "try" }) {
                state.tryWindow.show(state: state, openModels: { state.modelsWindow.show() })
            }
        }
    }

    func applicationWillTerminate(_ notification: Notification) {
        MainActor.assumeIsolated {
            Edition.current.willQuit?()
            AppDelegate.state?.stop()
        }
    }
}

/// The menu-bar app. The executable calls TraceEngineApp.main(); an edition
/// built on it sets Edition.current first.
public struct TraceEngineApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @State private var state: AppState
    private let updates = Updates()

    public init() {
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
            if let glyph = Artwork.menuBarGlyph {
                Image(nsImage: glyph)
            } else {
                Image(systemName: "circle.dashed")
            }
        }
        .menuBarExtraStyle(.window)

        Settings {
            SettingsView(state: state)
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
            a.cancelDownload = { state.downloads.cancel() }
            a.chooseOnline = { state.chooseOnline($0) }
            a.setUpOnline = { show(.models) }
            a.pauseSharing = { state.setSharingPaused(true) }
            a.resumeSharing = { state.setSharingPaused(false) }
            a.setOpensAtLogin = { state.setOpensAtLogin($0) }
            a.checkForUpdates = updates.check
            a.tryIt = { state.tryWindow.show(state: state, openModels: { show(.models) }) }
            return a
        }())
    }

    private func show(_ tab: SettingsTab) {
        state.settingsTab = tab
        NSApp.activate()
        openSettings()
    }
}
