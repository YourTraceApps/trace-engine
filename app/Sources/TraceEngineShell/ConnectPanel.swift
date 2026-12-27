import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// The window that appears by itself when another computer asks to connect
/// to this one: who is asking and the code both should show.
@MainActor
final class ConnectPanel {
    weak var state: AppState?
    private var panel: NSPanel?
    private var shown: ConnectRequestView.Step?
    private var from = ""

    func update(_ pool: PoolState?) {
        var step: ConnectRequestView.Step?
        if let join = pool?.join, join.asked {
            if join.open, !join.code.isEmpty {
                from = join.fromName
                step = join.confirmed ? .finishing : .match(code: join.code)
            } else if join.joined, shown != nil {
                step = .connected
            }
        }
        guard step != shown else { return }
        let first = shown == nil
        shown = step
        guard let step, let state else { panel?.orderOut(nil); return }
        let view = ConnectRequestView(from: from, step: step,
                                      answer: { state.answerConnect(code: $0, yes: $1) },
                                      done: { [weak self] in self?.panel?.orderOut(nil) })
        let panel = self.panel ?? makePanel()
        panel.contentView = NSHostingView(rootView: view)
        panel.setContentSize(panel.contentView!.fittingSize)
        if first {
            panel.center()
            NSApp.activate()
        }
        panel.makeKeyAndOrderFront(nil)
        self.panel = panel
    }

    private func makePanel() -> NSPanel {
        // No close button: the question is answered, or runs out.
        let p = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 380, height: 260),
                        styleMask: [.titled], backing: .buffered, defer: false)
        p.title = Brand.name
        p.titlebarAppearsTransparent = true
        p.level = .floating
        p.isReleasedWhenClosed = false
        p.hidesOnDeactivate = false
        return p
    }
}
