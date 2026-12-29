import AppKit
import SwiftUI

/// The small display at the bottom of the screen while an app on another
/// computer listens and writes. It never takes the keyboard from the app the
/// person is in.
@MainActor
@Observable
final class Pill {
    enum Showing: Equatable { case opening, listening, writing, note(String) }
    private(set) var showing: Showing?
    private(set) var name = ""
    /// How loud it has been, the newest last.
    private(set) var levels = [Float](repeating: 0, count: 14)
    @ObservationIgnored var cancel: (() -> Void)?
    @ObservationIgnored private var panel: NSPanel?
    @ObservationIgnored private var turn = 0

    func show(_ s: Showing, _ name: String, for time: Duration? = nil) {
        turn += 1; let mine = turn
        self.name = name; showing = s
        if s != .listening { levels = levels.map { _ in 0 } }
        place()
        guard let time else { return }
        Task { try? await Task.sleep(for: time); if turn == mine { hide() } }
    }
    func hide() { turn += 1; showing = nil; panel?.orderOut(nil) }
    func heard(_ level: Float) { if showing == .listening { levels = levels.dropFirst() + [level] } }

    private func place() {
        let p = panel ?? {
            let p = NSPanel(contentRect: .zero, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
            p.level = .statusBar; p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
            p.isOpaque = false; p.backgroundColor = .clear; p.hasShadow = true; p.hidesOnDeactivate = false; p.isReleasedWhenClosed = false
            p.contentView = NSHostingView(rootView: PillView(pill: self))
            panel = p
            return p
        }()
        let mouse = NSEvent.mouseLocation
        guard let screen = NSScreen.screens.first(where: { $0.frame.contains(mouse) }) ?? NSScreen.main else { return }
        let size = p.contentView?.fittingSize ?? CGSize(width: 200, height: 40)
        p.setFrame(NSRect(x: screen.visibleFrame.midX - size.width / 2, y: screen.visibleFrame.minY + 18, width: size.width, height: size.height), display: true)
        p.orderFrontRegardless()
    }
}

struct PillView: View {
    let pill: Pill
    var body: some View {
        HStack(spacing: 10) {
            switch pill.showing {
            case .listening:
                Circle().fill(.red).frame(width: 7, height: 7)
                HStack(spacing: 2.5) {
                    ForEach(Array(pill.levels.enumerated()), id: \.offset) { _, l in
                        Capsule().fill(.primary).frame(width: 3, height: 4 + 16 * CGFloat(l))
                    }
                }.frame(height: 20).animation(.easeOut(duration: 0.1), value: pill.levels)
                Button { pill.cancel?() } label: { Image(systemName: "xmark").font(.system(size: 10, weight: .bold)) }
                    .buttonStyle(.plain).foregroundStyle(.secondary).accessibilityLabel("Cancel")
            case .opening: ProgressView().controlSize(.small); Text("Opening \(pill.name)…")
            case .writing: ProgressView().controlSize(.small); Text("Writing…")
            case .note(let t): Text(t)
            case nil: EmptyView()
            }
        }
        .font(.system(size: 13, weight: .medium)).lineLimit(2).fixedSize()
        .padding(.horizontal, 16).frame(height: 38)
        .background(.regularMaterial, in: Capsule())
        .overlay(Capsule().strokeBorder(.primary.opacity(0.12)))
        .accessibilityElement(children: .contain).accessibilityLabel("\(pill.name) on another computer")
    }
}
