import AppKit
import UniformTypeIdentifiers

/// An app on another computer, shown by a small app of its own, so macOS
/// calls it by its name. macOS takes the name in the Dock from the bundle,
/// so there is one for each.
@MainActor
public final class WindowApp {
    /// What a bundle shows, kept in its Info.plist.
    public struct About: Codable, Equatable, Sendable {
        public var state: String, key: String, computer: String, computerName: String, app: String, name: String
        public init(state: String, key: String, computer: String, computerName: String, app: String, name: String) {
            self.state = state; self.key = key; self.computer = computer; self.computerName = computerName; self.app = app; self.name = name
        }
        static let field = "TraceEngineWindow"
        public static var mine: About? {
            (Bundle.main.object(forInfoDictionaryKey: field) as? String).flatMap { try? JSONDecoder().decode(About.self, from: Data($0.utf8)) }
        }
        private var plain: String { name.replacing("/", with: "-").replacing(":", with: "-") }
        var folder: URL { URL(filePath: state).appending(path: "windows") }
        var bundle: URL { folder.appending(path: "\(plain) via Trace Engine.app") }
        private var note: URL { folder.appending(path: "\(plain).json") }
        /// How it is going, for Trace Engine to read.
        public func say(_ s: Said) { try? JSONEncoder().encode(s).write(to: note, options: .atomic) }
        func said(by pid: pid_t) -> Said? { (try? Data(contentsOf: note)).flatMap { try? JSONDecoder().decode(Said.self, from: $0) }.flatMap { $0.pid == pid ? $0 : nil } }
    }
    public struct Said: Codable, Sendable {
        public var pid: pid_t, shown: Bool, why: String?
        public init(pid: pid_t, shown: Bool, why: String? = nil) { self.pid = pid; self.shown = shown; self.why = why }
    }

    public var opened: (() -> Void)?
    public var ended: ((String?) -> Void)?
    public private(set) var pages: [URL] = []
    private let about: About
    private var running: NSRunningApplication?
    private var over = false, shown = false

    /// `program` is the one inside Trace Engine.
    public init(_ about: About, icon: Data?, program: URL) {
        self.about = about
        Task { await open(icon, program) }
    }

    public func show() {
        guard let running else { return }
        // As from the Dock, which also brings back a window put away.
        NSWorkspace.shared.openApplication(at: running.bundleURL ?? about.bundle, configuration: NSWorkspace.OpenConfiguration())
    }
    public func visit(_ page: URL) {
        guard shown else { return pages.append(page) }
        NSWorkspace.shared.open([page], withApplicationAt: about.bundle, configuration: NSWorkspace.OpenConfiguration())
    }
    public func quit() { running?.terminate(); finish(nil) }

    private func open(_ icon: Data?, _ program: URL) async {
        let about = about
        do {
            try await Task.detached { try Self.make(about, icon, program) }.value
            let how = NSWorkspace.OpenConfiguration()
            how.addsToRecentItems = false; how.createsNewApplicationInstance = true
            running = try await NSWorkspace.shared.openApplication(at: about.bundle, configuration: how)
        } catch { return finish("Its window couldn’t be opened.") }
        guard let running else { return }
        if over { running.terminate(); return }
        while !over {
            let said = about.said(by: running.processIdentifier)
            if said?.shown == true, !shown { shown = true; opened?(); opened = nil; pages.forEach(visit); pages = [] }
            if running.isTerminated || said?.why != nil { return finish(said?.why) }
            try? await Task.sleep(for: .milliseconds(shown ? 500 : 100))
        }
    }

    private func finish(_ why: String?) {
        guard !over else { return }
        over = true; ended?(why); ended = nil
    }

    /// Makes the bundle, unless the one there is already the same.
    private nonisolated static func make(_ about: About, _ icon: Data?, _ program: URL) throws {
        let fm = FileManager.default, at = about.bundle
        let e = JSONEncoder(); e.outputFormatting = .sortedKeys
        let made = try fm.attributesOfItem(atPath: program.path)[.modificationDate] as? Date ?? .distantPast
        let id = "com.thomaspeel.traceengine.window." + about.key.utf8.map { String(format: "%02x", $0) }.joined().prefix(60)
        let info: [String: Any] = [
            "CFBundleName": about.name, "CFBundleDisplayName": at.deletingPathExtension().lastPathComponent, "CFBundleIdentifier": id,
            "CFBundleExecutable": "window", "CFBundlePackageType": "APPL", "CFBundleIconFile": "icon", "CFBundleShortVersionString": "1",
            "NSHighResolutionCapable": true, "LSMinimumSystemVersion": "26.0", "TraceEngineMade": "\(made.timeIntervalSince1970) \(icon?.count ?? 0)",
            About.field: String(decoding: try e.encode(about), as: UTF8.self),
        ]
        let old = NSDictionary(contentsOf: at.appending(path: "Contents/Info.plist")) as? [String: Any]
        if let old, NSDictionary(dictionary: old).isEqual(to: info) { return }
        let new = about.folder.appending(path: ".new-\(UUID().uuidString)/\(at.lastPathComponent)"), c = new.appending(path: "Contents")
        defer { try? fm.removeItem(at: new.deletingLastPathComponent()) }
        try fm.createDirectory(at: c.appending(path: "MacOS"), withIntermediateDirectories: true)
        try fm.createDirectory(at: c.appending(path: "Resources"), withIntermediateDirectories: true)
        try PropertyListSerialization.data(fromPropertyList: info, format: .xml, options: 0).write(to: c.appending(path: "Info.plist"))
        // Written afresh, not copied: a downloaded Trace Engine's files are
        // marked as such, and macOS would ask about this one again.
        let window = c.appending(path: "MacOS/window")
        try OwnSignature.replace(in: Data(contentsOf: program), id: id).write(to: window)
        try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: window.path)
        if let i = icon.flatMap(NSImage.init(data:)) { try save(i, in: c.appending(path: "Resources")) }
        try? fm.removeItem(at: at)
        try fm.moveItem(at: new, to: at)
    }

    private nonisolated static func save(_ i: NSImage, in dir: URL) throws {
        func drawn(_ side: Int) -> CGImage? {
            let c = CGContext(data: nil, width: side, height: side, bitsPerComponent: 8, bytesPerRow: 0, space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
            guard let c else { return nil }
            c.interpolationQuality = .high
            NSGraphicsContext.saveGraphicsState(); defer { NSGraphicsContext.restoreGraphicsState() }
            NSGraphicsContext.current = NSGraphicsContext(cgContext: c, flipped: false)
            i.draw(in: NSRect(x: 0, y: 0, width: side, height: side))
            return c.makeImage()
        }
        for (name, type, sides) in [("icon.icns", UTType.icns, [16, 32, 128, 256, 512]), ("icon.png", .png, [512])] {
            guard let to = CGImageDestinationCreateWithURL(dir.appending(path: name) as CFURL, type.identifier as CFString, sides.count, nil) else { continue }
            for s in sides { if let d = drawn(s) { CGImageDestinationAddImage(to, d, nil) } }
            CGImageDestinationFinalize(to)
        }
    }
}
