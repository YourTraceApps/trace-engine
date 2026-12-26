import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// The window that asks the user to approve an app. One request at a time;
/// it comes to the front when a request arrives and closes when none waits.
@MainActor
final class ApprovalPanel {
    weak var state: AppState?
    private var panel: NSPanel?
    private var shown: PendingRequest?

    func update(_ request: PendingRequest?) {
        guard request != shown else { return }
        shown = request
        guard let request, let state else {
            panel?.orderOut(nil)
            return
        }
        let view = ApprovalView(request: request) { approve in
            state.decide(request, approve: approve)
        }
        let panel = self.panel ?? makePanel()
        panel.contentView = NSHostingView(rootView: view)
        panel.setContentSize(panel.contentView!.fittingSize)
        panel.center()
        NSApp.activate()
        panel.makeKeyAndOrderFront(nil)
        self.panel = panel
    }

    private func makePanel() -> NSPanel {
        let p = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 380, height: 320),
                        styleMask: [.titled, .closable], backing: .buffered, defer: false)
        p.title = Brand.name
        p.titlebarAppearsTransparent = true
        p.level = .floating
        p.isReleasedWhenClosed = false
        p.hidesOnDeactivate = false
        return p
    }
}
