import AppKit

/// One app on another computer, open in a window here.
@MainActor
public final class AppSession {
    public let app: RemoteApp
    private let link: WindowLink
    private let viewer: AppViewer
    private var over = false
    /// Its window has come. Called once.
    public var opened: (() -> Void)?
    /// It ended, with why when that isn't the person's own doing.
    public var ended: ((String?) -> Void)?
    private var why: String?
    private var shown = false
    /// Web pages to open once the window has come.
    public private(set) var pages: [URL] = []

    public init(engine: Engine, computer: String, named name: String, app: RemoteApp) {
        self.app = app
        link = engine.link(to: computer)
        viewer = AppViewer(link: link, app: app, from: name)
        viewer.onClose = { [weak self] in self?.finish() }
        let link = link, scale = Double(NSScreen.main?.backingScaleFactor ?? 2)
        link.onReady = { link.send(.screen(width: 1100, height: 720, scale: scale, h264: nil)); link.send(.open(bundleID: app.id)) }
        link.onMessage = { [weak self] m in Task { @MainActor in self?.take(m) } }
        link.onEnd = { [weak self] in Task { @MainActor in self?.dropped(name) } }
        link.start()
    }

    public func show() { if shown { viewer.front() } }

    /// Asks the app to close, as its own close button would.
    public func close() { if shown { link.send(.close) } else { finish() } }

    /// Closes it for good.
    public func quit() { link.send(.close); finish() }

    /// Opens a web page in the app.
    public func visit(_ page: URL) {
        if shown { link.send(.visit(page.absoluteString)); show() } else { pages.append(page) }
    }

    private func take(_ m: Message) {
        switch m {
        case .window(let t, let w, let h):
            viewer.show(title: t, width: w, height: h)
            if !shown { shown = true; opened?(); opened = nil; pages.forEach(visit); pages = [] }
        case .problem(let p): why = p; if !shown { finish() }
        case .closed: finish()
        case .copied(let t): viewer.received(t)
        default: break
        }
    }

    private func dropped(_ name: String) {
        why = why ?? link.refusal ?? (shown ? "The connection to \(name) ended. \(app.name) is still open there." : "\(name) isn’t answering.")
        finish()
    }

    private func finish() {
        guard !over else { return }
        over = true
        viewer.finish(); link.stop()
        ended?(why); ended = nil
    }
}

extension Engine {
    /// The apps on another computer, or why it won't say.
    public func apps(on computer: String) async -> Result<[RemoteApp], AppsProblem> {
        let link = link(to: computer), (answers, feed) = AsyncStream.makeStream(of: Result<[RemoteApp], AppsProblem>.self)
        link.onReady = { link.send(.listApps) }
        link.onMessage = { m in
            if case .apps(let a) = m { feed.yield(.success(a)) }
            if case .problem(let p) = m { feed.yield(.failure(.init(p))) }
        }
        link.onEnd = { feed.yield(.failure(.init(link.refusal ?? "It isn’t answering."))) }
        link.start()
        let limit = Task { try? await Task.sleep(for: .seconds(20)); feed.yield(.failure(.init("It isn’t answering."))) }
        defer { limit.cancel(); link.stop() }
        for await a in answers { return a }
        return .failure(.init("It isn’t answering."))
    }
}

extension Engine {
    /// Every app another computer can add, or none if it can't say.
    public func store(on computer: String) async -> [StoreApp] {
        let link = link(to: computer), (answers, feed) = AsyncStream.makeStream(of: [StoreApp].self)
        link.onReady = { link.send(.store) }
        link.onMessage = { m in
            if case .stored(let a) = m { feed.yield(a) }
            if case .problem = m { feed.yield([]) }
        }
        link.onEnd = { feed.yield([]) }
        link.start()
        // The first time, it fetches the list itself.
        let limit = Task { try? await Task.sleep(for: .seconds(180)); feed.yield([]) }
        defer { limit.cancel(); link.stop() }
        for await a in answers { return a }
        return []
    }
}

extension Engine {
    /// Adds an app to a Linux computer, and says why if it can't.
    public func install(_ flathub: String, on computer: String) async -> AppsProblem? {
        await ask(computer) { link in link.send(.install(flathub)) }
    }

    /// Copies files of a browser profile to the same browser on another
    /// computer, and says why if it can't.
    public func bring(_ files: [URL], to app: String, on computer: String) async -> AppsProblem? {
        await ask(computer) { link in
            DispatchQueue.global(qos: .userInitiated).async {
                for f in files {
                    guard let r = try? FileHandle(forReadingFrom: f) else { continue }
                    while let part = try? r.read(upToCount: 4 << 20), !part.isEmpty {
                        link.send(.bring(bundleID: app, name: f.lastPathComponent, data: part))
                    }
                    try? r.close()
                }
                link.send(.brought)
            }
        }
    }

    private func ask(_ computer: String, _ start: @escaping @Sendable (WindowLink) -> Void) async -> AppsProblem? {
        enum Said { case going, done, no(String) }
        let link = link(to: computer), (answers, feed) = AsyncStream.makeStream(of: Said.self)
        link.onReady = { start(link) }
        link.onMessage = { m in
            switch m {
            case .installing: feed.yield(.going)
            case .installed: feed.yield(.done)
            case .problem(let p): feed.yield(.no(p))
            default: break
            }
        }
        link.onEnd = { feed.yield(.no(link.refusal ?? "The connection ended. If it was being added, that carries on there.")) }
        link.start()
        defer { link.stop() }
        // One from before this says nothing at all.
        let limit = Task { try? await Task.sleep(for: .seconds(15)); if !Task.isCancelled { feed.yield(.no("Update Trace Engine on that computer first.")) } }
        defer { limit.cancel() }
        for await a in answers {
            switch a {
            case .going: limit.cancel()
            case .done: return nil
            case .no(let p): return .init(p)
            }
        }
        return .init("It isn’t answering.")
    }
}

public struct AppsProblem: Error, Sendable { public let words: String; init(_ w: String) { words = w } }
