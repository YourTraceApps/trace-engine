import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// Runs the Try It window.
@MainActor
final class TryController {
    private var window: NSWindow?

    func show(state: AppState, openModels: @escaping () -> Void) {
        let w = window ?? {
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 480, height: 440),
                             styleMask: [.titled, .closable], backing: .buffered, defer: false)
            w.title = "Try It"
            w.isReleasedWhenClosed = false
            w.contentView = NSHostingView(rootView: TryRoot(state: state, openModels: openModels))
            w.center()
            return w
        }()
        NSApp.activate()
        w.makeKeyAndOrderFront(nil)
        window = w
    }
}

/// Keeps Try It in step with the app: the model in use, or why there isn't one.
private struct TryRoot: View {
    let state: AppState
    let openModels: () -> Void

    var body: some View {
        TryView(model: state.quickestModel, problem: state.tryProblem,
                ask: { [client = state.client] q in try await client.ask(q) },
                openModels: openModels,
                runJob: { [client = state.client] show in
                    // Later numbers take longer, so the pieces are shuffled.
                    let step = 60_000
                    let id = try await client.startJob("try", name: "Try It", inputs: (0..<60).shuffled().map { Data("\($0 * step) \(($0 + 1) * step)".utf8) })
                    while true {
                        let job = try await client.job(id)
                        show(job)
                        if !job.running { return }
                        try await Task.sleep(for: .milliseconds(200))
                    }
                })
    }
}

extension AppState {
    /// The smallest installed model. Try It asks this one so it answers quickly.
    var quickestModel: String? {
        models.filter { $0.sizeBytes > 0 }.min(by: { $0.sizeBytes < $1.sizeBytes })?.name ?? models.first?.name
    }

    /// Why Try It can't ask right now, in words to show.
    var tryProblem: String? {
        if isStopped { return "Trace Engine is off. Turn it on from the menu bar." }
        let content = menuContent
        if case .off(let why) = content.engine { return why }
        if case .starting = content.engine { return "Trace Engine is starting…" }
        return content.problem
    }
}
