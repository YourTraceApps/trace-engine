import AppKit
import ApplicationServices
import ScreenCaptureKit

/// The Mac the app runs on. It opens the app, sends pictures of its window,
/// and gives it the pointer and keys that come back.
///
/// Only the app that was asked for is ever in the picture: the capture is made
/// of that app's windows alone, so nothing else on this Mac's screen is sent.
@MainActor
public final class AppHost: NSObject {
    /// What this Mac's owner has to allow before it can do this.
    public static var canSee: Bool { CGPreflightScreenCaptureAccess() }
    public static var canControl: Bool { AXIsProcessTrusted() }
    public static func askToSee() { CGRequestScreenCaptureAccess() }
    public static func askToControl() { _ = AXIsProcessTrustedWithOptions(["AXTrustedCheckOptionPrompt": true] as CFDictionary) }

    /// Apps being opened here for another computer, by bundle ID. Whoever
    /// watches what opens on this Mac leaves these alone.
    public private(set) static var opening: Set<String> = []

    private let link: WindowLink
    /// Called when the first message comes.
    var began: (() -> Void)?
    /// Keys and clicks go straight to the app, and the pointer stays where it
    /// is, so the app can be used while somebody works at this Mac. Some apps
    /// ignore clicks sent that way; `front` brings the app forward instead.
    public var front: Bool
    private var app: NSRunningApplication?
    private var stream: SCStream?
    private var window: (id: CGWindowID, frame: CGRect, title: String)?
    private var watch: Task<Void, Never>?
    private let capture: Capture
    private var clip = NSPasteboard.general.changeCount
    private let source = CGEventSource(stateID: .privateState)

    public init(link: WindowLink, front: Bool) {
        self.link = link; self.front = front; capture = Capture(link)
        super.init()
        // One at a time and in order: a key let go must not overtake its press.
        let (messages, feed) = AsyncStream.makeStream(of: Message.self)
        link.onMessage = { feed.yield($0) }
        Task { @MainActor [weak self] in
            for await m in messages {
                self?.began?(); self?.began = nil
                await self?.take(m)
            }
        }
        capture.stopped = { [weak self] in Task { @MainActor in self?.ended("The picture stopped.") } }
    }

    // MARK: Messages

    private func take(_ m: Message) async {
        switch m {
        case .listApps: link.send(.apps(Self.installed()))
        case .screen(_, _, _, let old): capture.encoder.codec = old == true ? .h264 : .hevc
        case .open(let id): await open(id)
        case .pointer(let p): pointer(p)
        case .scroll(let x, let y, let dx, let dy): scroll(x, y, dx, dy)
        case .key(let code, let down, let flags, let text): key(code, down, flags, text)
        case .resize(let w, let h): resize(w, h)
        case .visit(let page): visit(page)
        case .needPicture: capture.encoder.refresh()
        case .copied(let text):
            let b = NSPasteboard.general; b.clearContents(); b.setString(text, forType: .string); clip = b.changeCount
        case .ping(let t): link.send(.pong(t))
        case .close: stop(); link.send(.closed)
        default: break
        }
    }

    /// The apps in this Mac's Applications folders.
    nonisolated public static func installed() -> [RemoteApp] {
        let fm = FileManager.default, places = ["/Applications", "/Applications/Utilities", "/System/Applications", "/System/Applications/Utilities", NSHomeDirectory() + "/Applications"]
        var seen = Set<String>(), out: [RemoteApp] = []
        let web = Set(NSWorkspace.shared.urlsForApplications(toOpen: URL(string: "https://example.com")!).compactMap { Bundle(url: $0)?.bundleIdentifier })
        for p in places {
            for f in (try? fm.contentsOfDirectory(atPath: p)) ?? [] where f.hasSuffix(".app") {
                let path = p + "/" + f
                guard let id = Bundle(path: path)?.bundleIdentifier, seen.insert(id).inserted else { continue }
                out.append(RemoteApp(id: id, name: fm.displayName(atPath: path).replacingOccurrences(of: ".app", with: ""), icon: icon(path), web: web.contains(id) ? true : nil))
            }
        }
        return out.sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }

    nonisolated private static func icon(_ path: String) -> Data? {
        let side = 64, image = NSWorkspace.shared.icon(forFile: path)
        guard let r = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: side, pixelsHigh: side, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0) else { return nil }
        NSGraphicsContext.saveGraphicsState(); NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: r)
        image.draw(in: NSRect(x: 0, y: 0, width: side, height: side))
        NSGraphicsContext.restoreGraphicsState()
        return r.representation(using: .png, properties: [:])
    }

    // MARK: The app

    private func open(_ id: String) async {
        guard Self.canSee else { Self.askToSee(); return link.send(.problem("On the other Mac, allow Screen Recording for this app in System Settings, then try again.")) }
        guard Self.canControl else { Self.askToControl(); return link.send(.problem("On the other Mac, allow Accessibility for this app in System Settings, then try again.")) }
        guard let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id) else { return link.send(.problem("That app isn’t on the other Mac.")) }
        let how = NSWorkspace.OpenConfiguration(); how.activates = front; how.addsToRecentItems = false
        Self.opening.insert(id)
        Task { try? await Task.sleep(for: .seconds(20)); Self.opening.remove(id) }
        do { app = try await NSWorkspace.shared.openApplication(at: url, configuration: how) } catch { return link.send(.problem("The other Mac couldn’t open it: \(error.localizedDescription)")) }
        watch?.cancel()
        watch = Task { [weak self] in
            var missing = 0
            while !Task.isCancelled, let self {
                if await look() { missing = 0 } else { missing += 1 }
                if app?.isTerminated == true { return ended("The app was closed on the other Mac.") }
                if missing == 40, window == nil { return ended("The app opened, but it has no window to show.") }
                if missing == 12, window != nil { return ended("Its window was closed.") }
                copyBack()
                try? await Task.sleep(for: .milliseconds(250))
            }
        }
    }

    private func visit(_ page: String) {
        guard let u = URL(string: page), ["http", "https"].contains(u.scheme?.lowercased()), u.host() != nil, let at = app?.bundleURL else { return }
        let how = NSWorkspace.OpenConfiguration(); how.activates = front; how.addsToRecentItems = false
        NSWorkspace.shared.open([u], withApplicationAt: at, configuration: how)
    }

    /// Finds the app's main window and follows it as it moves or changes size.
    private func look() async -> Bool {
        guard let pid = app?.processIdentifier, let c = try? await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true) else { return false }
        let mine = c.windows.filter { $0.owningApplication?.processID == pid && $0.windowLayer == 0 && $0.frame.width > 80 && $0.frame.height > 60 }
        guard let w = mine.first(where: { $0.windowID == window?.id }) ?? mine.max(by: { $0.frame.width * $0.frame.height < $1.frame.width * $1.frame.height }) else { return false }
        let title = w.title ?? app?.localizedName ?? ""
        if let old = window, old.id == w.windowID, old.frame == w.frame, stream != nil {
            if old.title != title { window?.title = title; link.send(.window(title: title, width: w.frame.width, height: w.frame.height)) }
            return true
        }
        guard let display = c.displays.first(where: { $0.frame.intersects(w.frame) }) ?? c.displays.first, let owner = w.owningApplication else { return false }
        // The app's windows and nothing else, so its menus and sheets show too.
        let filter = SCContentFilter(display: display, including: [owner], exceptingWindows: [])
        let scale = Double(filter.pointPixelScale), f = SCStreamConfiguration()
        f.sourceRect = w.frame.offsetBy(dx: -display.frame.minX, dy: -display.frame.minY)
        f.width = Int(w.frame.width * scale) & ~1; f.height = Int(w.frame.height * scale) & ~1
        f.minimumFrameInterval = CMTime(value: 1, timescale: 60); f.queueDepth = 4
        f.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange; f.colorSpaceName = CGColorSpace.sRGB; f.colorMatrix = CGDisplayStream.yCbCrMatrix_ITU_R_709_2
        f.capturesAudio = true; f.sampleRate = 48_000; f.channelCount = 2; f.excludesCurrentProcessAudio = true
        f.showsCursor = false; f.backgroundColor = .clear
        do {
            if let stream { try await stream.updateContentFilter(filter); try await stream.updateConfiguration(f) } else {
                let s = SCStream(filter: filter, configuration: f, delegate: capture)
                try s.addStreamOutput(capture, type: .screen, sampleHandlerQueue: capture.queue)
                try s.addStreamOutput(capture, type: .audio, sampleHandlerQueue: capture.queue)
                try await s.startCapture(); stream = s
            }
        } catch { return false }
        window = (w.windowID, w.frame, title)
        link.send(.window(title: title, width: w.frame.width, height: w.frame.height))
        capture.encoder.refresh()
        return true
    }

    private func ended(_ why: String) { link.send(.problem(why)); link.send(.closed); stop() }

    /// Stops showing it. The app itself stays open, as it would have here.
    public func stop() {
        watch?.cancel(); watch = nil; window = nil
        if let s = stream { stream = nil; Task { try? await s.stopCapture() } }
    }

    private func copyBack() {
        let b = NSPasteboard.general
        guard window != nil, b.changeCount != clip else { return }
        clip = b.changeCount
        // Password managers mark what they copy; that never leaves this Mac.
        guard b.types?.contains(NSPasteboard.PasteboardType("org.nspasteboard.ConcealedType")) != true, let t = b.string(forType: .string), t.utf8.count < 1 << 20 else { return }
        link.send(.copied(t))
    }

    // MARK: Pointer and keys

    private func place(_ x: Double, _ y: Double) -> CGPoint? {
        guard let f = window?.frame, x.isFinite, y.isFinite else { return nil }
        return CGPoint(x: f.minX + f.width * min(1, max(0, x)), y: f.minY + f.height * min(1, max(0, y)))
    }

    private func post(_ e: CGEvent?) {
        guard let e, let app, window != nil, !app.isTerminated else { return }
        if front { e.post(tap: .cghidEventTap) } else { e.postToPid(app.processIdentifier) }
    }

    private func pointer(_ p: Pointer) {
        guard let at = place(p.x, p.y), let id = window?.id else { return }
        let right = p.button == 1, type: CGEventType = switch p.kind {
        case .move: .mouseMoved
        case .down: right ? .rightMouseDown : .leftMouseDown
        case .up: right ? .rightMouseUp : .leftMouseUp
        case .drag: right ? .rightMouseDragged : .leftMouseDragged
        }
        if p.kind == .down, front, app?.isActive == false { app?.activate() }
        let e = CGEvent(mouseEventSource: source, mouseType: type, mouseCursorPosition: at, mouseButton: right ? .right : .left)
        e?.setIntegerValueField(.mouseEventClickState, value: Int64(p.clicks))
        e?.setIntegerValueField(.mouseEventWindowUnderMousePointer, value: Int64(id))
        e?.setIntegerValueField(.mouseEventWindowUnderMousePointerThatCanHandleThisEvent, value: Int64(id))
        e?.flags = CGEventFlags(rawValue: p.flags)
        post(e)
    }

    private func scroll(_ x: Double, _ y: Double, _ dx: Double, _ dy: Double) {
        guard let at = place(x, y), dx.isFinite, dy.isFinite, abs(dx) < 10_000, abs(dy) < 10_000 else { return }
        let e = CGEvent(scrollWheelEvent2Source: source, units: .pixel, wheelCount: 2, wheel1: Int32(dy), wheel2: Int32(dx), wheel3: 0)
        e?.location = at; post(e)
    }

    private func key(_ code: UInt16, _ down: Bool, _ flags: UInt64, _ text: String) {
        if down, front, app?.isActive == false { app?.activate() }
        let e = CGEvent(keyboardEventSource: source, virtualKey: code, keyDown: down)
        e?.flags = CGEventFlags(rawValue: flags)
        // The two may have different keyboards: what was typed is what counts.
        if CGEventFlags(rawValue: flags).isDisjoint(with: [.maskCommand, .maskControl]), let c = text.unicodeScalars.first, c.value >= 0x20, c.value != 0x7F, !(0xF700...0xF8FF).contains(c.value) {
            let units = Array(text.utf16.prefix(20)); e?.keyboardSetUnicodeString(stringLength: units.count, unicodeString: units)
        }
        post(e)
    }

    private func resize(_ w: Double, _ h: Double) {
        guard let app, (200...8000).contains(w), (150...8000).contains(h) else { return }
        let element = AXUIElementCreateApplication(app.processIdentifier)
        var v: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXMainWindowAttribute as CFString, &v) == .success, let v, CFGetTypeID(v) == AXUIElementGetTypeID() else { return }
        var size = CGSize(width: w, height: h)
        if let s = AXValueCreate(.cgSize, &size) { AXUIElementSetAttributeValue(v as! AXUIElement, kAXSizeAttribute as CFString, s) }
    }
}

/// Keeps a connection waiting at this Mac's Trace Engine for another computer
/// to use an app here, and serves each one that comes.
@MainActor
public final class HostWaiting {
    private let engine: Engine
    private let front: Bool
    private var hosts: [ObjectIdentifier: AppHost] = [:]
    private var next: WindowLink?
    private var running = true
    public var inUse: ((Int) -> Void)?

    public init(engine: Engine, front: Bool) { self.engine = engine; self.front = front; wait() }
    public func stop() { running = false; next?.stop(); hosts.values.forEach { $0.stop() }; hosts = [:] }

    private func wait() {
        guard running else { return }
        let link = engine.waiting(), id = ObjectIdentifier(link)
        next = link
        let host = AppHost(link: link, front: front)
        host.began = { [weak self] in
            self?.hosts[id] = host
            self?.inUse?(self?.hosts.count ?? 0)
            self?.wait() // ready for the next one
        }
        link.onEnd = { [weak self] in Task { @MainActor in
            guard let self else { return }
            if self.hosts.removeValue(forKey: id) != nil { host.stop(); self.inUse?(self.hosts.count); return }
            // Trace Engine isn't there, or restarted.
            try? await Task.sleep(for: .seconds(2))
            self.wait()
        } }
        link.start()
    }
}

/// Receives the pictures away from the main thread and compresses them.
final class Capture: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    let queue = DispatchQueue(label: "trace.window.capture", qos: .userInteractive)
    let encoder: Encoder
    private let link: WindowLink
    private var quiet = 24_000 // silent samples so far
    var stopped: (@Sendable () -> Void)?
    init(_ link: WindowLink) { self.link = link; encoder = Encoder { link.send($0) } }

    func stream(_: SCStream, didOutputSampleBuffer sample: CMSampleBuffer, of type: SCStreamOutputType) {
        if type == .audio { return hear(sample) }
        guard type == .screen, let image = sample.imageBuffer,
              let info = (CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]])?.first,
              let raw = info[.status] as? Int, SCFrameStatus(rawValue: raw) == .complete else { return }
        // Behind already: leave this one out, before it is compressed, so
        // the ones that follow still make sense to the other side.
        if link.backlog > 1 << 20 { return }
        encoder.encode(image, at: sample.presentationTimeStamp)
    }

    /// Sends what the app plays, and nothing while it is silent.
    private func hear(_ sample: CMSampleBuffer) {
        guard link.backlog < 1 << 20 else { return }
        try? sample.withAudioBufferList { list, _ in
            guard let first = list.first, let left = first.mData?.assumingMemoryBound(to: Float.self) else { return }
            let apart = list.count > 1, step = apart ? 1 : max(1, Int(first.mNumberChannels))
            let right = apart ? (list[1].mData?.assumingMemoryBound(to: Float.self) ?? left) : left + min(1, step - 1)
            let n = Int(first.mDataByteSize) / 4 / step
            var out = [Int16](repeating: 0, count: n * 2), loud = false
            for i in 0..<n {
                out[i * 2] = Int16(max(-1, min(1, left[i * step])) * 32767); out[i * 2 + 1] = Int16(max(-1, min(1, right[i * step])) * 32767)
                loud = loud || out[i * 2] != 0 || out[i * 2 + 1] != 0
            }
            quiet = loud ? 0 : quiet + n
            if quiet < 24_000 { link.send(sound: out.withUnsafeBytes { Data($0) }) }
        }
    }
    func stream(_: SCStream, didStopWithError _: any Error) { stopped?() }
}
