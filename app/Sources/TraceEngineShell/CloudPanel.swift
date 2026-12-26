import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// The window that shows a question before it goes to an online model. One
/// question at a time; it comes to the front when one arrives and closes
/// when none waits.
@MainActor
final class CloudPanel {
    weak var state: AppState?
    private var panel: NSPanel?
    private var shown: String?

    func update(_ question: CloudQuestion?) {
        guard question?.id != shown else { return }
        shown = question?.id
        guard let question, let state else {
            panel?.orderOut(nil)
            return
        }
        let view = CloudSendView(question: question) { send in
            state.decideCloud(question, send: send)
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
        let p = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 460, height: 480),
                        styleMask: [.titled, .closable], backing: .buffered, defer: false)
        p.title = Brand.name
        p.titlebarAppearsTransparent = true
        p.level = .floating
        p.isReleasedWhenClosed = false
        p.hidesOnDeactivate = false
        return p
    }
}
