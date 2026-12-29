import AppKit
import AVFoundation

/// A window on this Mac showing an app that runs on another one.
@MainActor
public final class AppViewer: NSObject, NSWindowDelegate {
    public let window: NSWindow
    public var onClose: (() -> Void)?
    /// Closing the window only puts it away.
    var staysOpen = false
    var putAway: (() -> Void)?
    /// Its window waits until the person asks for it.
    var quiet = false
    private let link: WindowLink
    private let face: Face
    private let from: String
    private var sizing = false
    private let speaker = Speaker()
    private var clip = NSPasteboard.general.changeCount

    public init(link: WindowLink, app: RemoteApp, from: String) {
        self.link = link; self.from = from
        face = Face(link: link)
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 900, height: 600), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        super.init()
        window.title = app.name; window.subtitle = "On \(from)"
        window.isReleasedWhenClosed = false; window.contentView = face; window.delegate = self
        window.acceptsMouseMovedEvents = true
        let unpack = Unpacker()
        nonisolated(unsafe) let layer = face.pictures.sampleBufferRenderer
        // Called on the link's own queue, one at a time; the renderer takes
        // pictures from any thread, so the main thread never holds one up.
        link.onPicture = { [link] p in
            guard let s = unpack.sample(p) else { link.send(.needPicture); return }
            if layer.status == .failed || layer.requiresFlushToResumeDecoding { layer.flush(); link.send(.needPicture) }
            layer.enqueue(s)
        }
        link.onSound = { [speaker] in speaker.play($0) }
        face.willUse = { [weak self] in self?.sendCopied() }
        window.center()
    }

    public func show(title: String, width: Double, height: Double) {
        window.title = title.isEmpty ? window.title : title
        guard !window.inLiveResize, width > 0, height > 0 else { return }
        let room = (window.screen ?? NSScreen.main)?.visibleFrame.size ?? CGSize(width: 1440, height: 850)
        let scale = min(1, room.width / width, (room.height - 40) / height), size = NSSize(width: width * scale, height: height * scale)
        if window.contentView?.frame.size != size {
            sizing = true
            let top = window.frame.maxY; window.setContentSize(size); window.setFrameTopLeftPoint(NSPoint(x: window.frame.minX, y: top))
            sizing = false
        }
        if !window.isVisible, !came { came = true; window.center(); window.makeFirstResponder(face); if !quiet { front() } }
    }

    /// Puts the window in front of everything and gives it the keyboard.
    ///
    /// macOS lets an app come forward by itself only when the person was
    /// already using it. Here they opened another one, from Spotlight say, and
    /// this window stands in for it, so without more it would open behind.
    /// Being opened, as from the Dock, does bring an app forward.
    public func front() {
        if window.isMiniaturized { window.deminiaturize(nil) }
        if NSApp.activationPolicy() != .regular { NSApp.setActivationPolicy(.regular) }
        window.makeKeyAndOrderFront(nil); window.orderFrontRegardless()
        NSApp.activate()
        Task { [window] in
            try? await Task.sleep(for: .milliseconds(120))
            guard !NSApp.isActive, window.isVisible else { return }
            let how = NSWorkspace.OpenConfiguration(); how.addsToRecentItems = false
            _ = try? await NSWorkspace.shared.openApplication(at: Bundle.main.bundleURL, configuration: how)
            window.makeKeyAndOrderFront(nil)
        }
    }

    public func received(_ text: String) { let b = NSPasteboard.general; b.clearContents(); b.setString(text, forType: .string); clip = b.changeCount }

    /// What was copied here goes across only once the person is using the window.
    private func sendCopied() {
        let b = NSPasteboard.general; guard b.changeCount != clip else { return }
        clip = b.changeCount
        guard b.types?.contains(NSPasteboard.PasteboardType("org.nspasteboard.ConcealedType")) != true, let t = b.string(forType: .string), t.utf8.count < 1 << 20 else { return }
        link.send(.copied(t))
    }

    public func windowDidEndLiveResize(_: Notification) { let s = face.frame.size; link.send(.resize(width: s.width, height: s.height)) }
    public func windowDidResignKey(_: Notification) { face.release() }
    private var asked = false, came = false
    /// Closes the app's own window over there, which may ask about unsaved
    /// work first. Closing again, or closing while it isn't answering, closes
    /// only this one and leaves the app open.
    public func windowShouldClose(_: NSWindow) -> Bool {
        if staysOpen { window.orderOut(nil); putAway?(); return false }
        if asked { return true }
        asked = true; link.send(.close)
        Task { try? await Task.sleep(for: .seconds(6)); asked = false }
        return false
    }
    /// The app's window has closed.
    public func finish() { onClose = nil; window.close() }
    public func windowWillClose(_: Notification) { link.stop(); speaker.stop(); onClose?() }
}

/// Shows the pictures, and passes on the pointer and keys.
final class Face: NSView {
    let pictures = AVSampleBufferDisplayLayer()
    var willUse: (() -> Void)?
    private let link: WindowLink
    private var held = Set<UInt16>(), flags: UInt64 = 0

    init(link: WindowLink) {
        self.link = link; super.init(frame: .zero)
        wantsLayer = true; layer = CALayer(); layer?.backgroundColor = NSColor.windowBackgroundColor.cgColor
        pictures.videoGravity = .resize; layer?.addSublayer(pictures)
    }
    required init?(coder _: NSCoder) { nil }
    override var acceptsFirstResponder: Bool { true }
    override var isFlipped: Bool { true }
    override func acceptsFirstMouse(for _: NSEvent?) -> Bool { true }
    override func layout() { super.layout(); CATransaction.begin(); CATransaction.setDisableActions(true); pictures.frame = bounds; CATransaction.commit() }

    private func spot(_ e: NSEvent) -> (Double, Double) { let p = convert(e.locationInWindow, from: nil); return (p.x / max(1, bounds.width), p.y / max(1, bounds.height)) }
    private func point(_ kind: Pointer.Kind, _ e: NSEvent, _ button: Int = 0) {
        let (x, y) = spot(e), clicks = kind == .move ? 0 : e.clickCount
        link.send(.pointer(Pointer(kind: kind, x: x, y: y, button: button, clicks: clicks, flags: UInt64(e.modifierFlags.rawValue))))
    }
    override func mouseDown(with e: NSEvent) { willUse?(); point(.down, e) }
    override func mouseUp(with e: NSEvent) { point(.up, e) }
    override func mouseDragged(with e: NSEvent) { point(.drag, e) }
    override func mouseMoved(with e: NSEvent) { if bounds.contains(convert(e.locationInWindow, from: nil)) { point(.move, e) } }
    override func rightMouseDown(with e: NSEvent) { willUse?(); point(.down, e, 1) }
    override func rightMouseUp(with e: NSEvent) { point(.up, e, 1) }
    override func rightMouseDragged(with e: NSEvent) { point(.drag, e, 1) }
    override func scrollWheel(with e: NSEvent) {
        let (x, y) = spot(e), k = e.hasPreciseScrollingDeltas ? 1.0 : 12.0
        link.send(.scroll(x: x, y: y, dx: e.scrollingDeltaX * k, dy: e.scrollingDeltaY * k))
    }

    private func text(_ e: NSEvent) -> String {
        (e.modifierFlags.isDisjoint(with: [.command, .control]) ? e.characters : e.charactersIgnoringModifiers) ?? ""
    }
    private func key(_ e: NSEvent, _ down: Bool) {
        if down { held.insert(e.keyCode) } else { held.remove(e.keyCode) }
        link.send(.key(code: e.keyCode, down: down, flags: UInt64(e.modifierFlags.rawValue), text: text(e)))
    }
    override func keyDown(with e: NSEvent) { willUse?(); key(e, true) }
    override func keyUp(with e: NSEvent) { key(e, false) }
    override func flagsChanged(with e: NSEvent) {
        let new = UInt64(e.modifierFlags.rawValue), down = new & 0xFFFF_0000 & ~flags != 0; flags = new
        link.send(.key(code: e.keyCode, down: down, flags: new, text: ""))
    }
    /// Shortcuts belong to the app being shown, Command-W too: there it closes
    /// a tab. Hiding and minimising are for the window here, and quitting
    /// closes the app being shown, never Trace Engine.
    override func performKeyEquivalent(with e: NSEvent) -> Bool {
        guard e.type == .keyDown, window?.firstResponder === self, e.modifierFlags.contains(.command) else { return false }
        let k = e.charactersIgnoringModifiers ?? ""
        if ["h", "m", "`"].contains(k) { return false }
        if k == "q" { window?.performClose(nil); return true }
        willUse?()
        // A Mac never says when a key pressed with Command is let go.
        key(e, true); key(e, false)
        return true
    }
    /// Lets go of every key, so none stays down on the other Mac.
    func release() { for k in held { link.send(.key(code: k, down: false, flags: 0, text: "")) }; held = []; flags = 0 }
}
