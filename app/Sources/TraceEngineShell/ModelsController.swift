import AppKit
import Observation
import SwiftUI
import TraceEngineCore
import TraceEngineUI
import UniformTypeIdentifiers

/// Runs the Models window.
@MainActor
@Observable
final class ModelsController {
    var content = ModelsContent(installed: [], recommended: [], memoryGB: 0, job: .idle)
    @ObservationIgnored private let client: AdminClient
    @ObservationIgnored let downloads: Downloads
    @ObservationIgnored private var window: NSWindow?
    @ObservationIgnored private var job: Task<Void, Never>?
    @ObservationIgnored private var following: Task<Void, Never>?
    @ObservationIgnored var onChange: () -> Void = {}

    init(client: AdminClient, downloads: Downloads) {
        self.client = client
        self.downloads = downloads
    }

    /// The actions the Models view uses, in the window or inside setup.
    func makeActions() -> ModelsActions {
        var a = ModelsActions(
            makeDefault: { [weak self] m in self?.makeDefault(m) },
            remove: { [weak self] m in self?.remove(m) },
            download: { [weak self] n in self?.download(n) },
            chooseFile: { [weak self] in self?.chooseFile() },
            cancel: { [weak self] in self?.cancel() },
            search: { [weak self] text, everyone in
                let memory = await self?.memoryForSearch() ?? 16
                return try await ModelSearch().search(text, memoryGB: memory, everyone: everyone)
            })
        a.chooseOnline = { [weak self] m in self?.after { try await $0.setDefaultModel(m) } }
        a.orderOnline = { [weak self] ids in self?.after { try await $0.saveCloud(order: ids) } }
        a.onlineOffers = { [weak self] o in
            (try? await self?.client.checkOnline(provider: o.provider, baseURL: o.address, key: "", account: o.account)) ?? []
        }
        a.saveOnline = { [weak self] o, key in await self?.saveOnline(o, newKey: key) }
        a.setOnlineAsks = { [weak self] ask in self?.after { try await $0.saveCloud(sendWithoutAsking: !ask) } }
        a.setOnlineEnabled = { [weak self] on in self?.after { try await $0.saveCloud(enabled: on) } }
        a.removeOnline = { [weak self] account in self?.after { try await $0.saveCloud(remove: account) } }
        a.connectOnline = { [weak self] service, key in await self?.connectOnline(service, key: key) }
        a.checkBigger = { [weak self] in self?.changeBigger { try await $0.checkBigger() } }
        a.cancelBigger = { [weak self] in self?.changeBigger { try await $0.cancelBigger() } }
        a.downloadBigger = { [weak self] m in self?.changeBigger { try await $0.downloadBigger(m.name) } }
        a.removeBigger = { [weak self] m in self?.changeBigger { try await $0.deleteBigger(m.name) } }
        a.useBigger = { [weak self] m in self?.changeBigger { try await $0.setDefaultModel(m.name) } }
        a.setRoom = { [weak self] m, n in self?.after { try await $0.setRoom(m.name, tokens: n) } }
        a.useElsewhere = { [weak self] m in self?.after { try await $0.setDefaultModel(m) } }
        a.openKeyPage = { NSWorkspace.shared.open($0) }
        return a
    }

    /// Runs a change, then shows the result everywhere.
    private func after(_ change: @escaping @Sendable (AdminClient) async throws -> Void) {
        let client = self.client
        Task {
            try? await change(client)
            await reload()
        }
    }

    /// Runs a change to the bigger models, shows its problem if it has one,
    /// and follows what it started until that ends.
    private func changeBigger(_ change: @escaping @Sendable (AdminClient) async throws -> Void) {
        let client = self.client
        Task {
            var problem: String?
            do { try await change(client) } catch GatewayError.refused(_, let msg) { problem = msg } catch {
                problem = "Trace Engine needs to be on for this."
            }
            await reload()
            if let problem { content.bigger.error = problem }
        }
    }

    /// Reads the bigger models each second while one downloads or this Mac
    /// is being checked.
    private func followBigger() {
        guard content.bigger.busy, following == nil else { return }
        following = Task { [weak self] in
            while !Task.isCancelled, let self, self.content.bigger.busy {
                try? await Task.sleep(for: .seconds(1))
                if let b = try? await self.client.bigger() { self.content.bigger = b }
            }
            self?.following = nil
            self?.onChange()
        }
    }

    /// Checks the service (a key, or a signed-in Claude Code or Codex),
    /// picks a model and turns it on. Returns words to show if it fails.
    func connectOnline(_ service: OnlineService, key: String) async -> String? {
        do {
            let list = try await client.checkOnline(provider: service.id, baseURL: service.baseURL, key: key)
            guard let pick = service.recommend(list) else {
                return "That works, but the service offered no models to chat with."
            }
            try await client.saveCloud(enabled: true, add: !service.isPlan, provider: service.id, baseURL: service.baseURL,
                                       models: [pick], apiKey: service.isPlan ? "" : key)
            // The first online model set up becomes nothing special; the
            // person picks one in "Model in use" when they want it for all apps.
            await reload()
            return nil
        } catch GatewayError.refused(_, let msg) {
            return msg.prefix(1).uppercased() + msg.dropFirst()
        } catch {
            return "Trace Engine needs to be on to check this."
        }
    }

    /// Saves what the person changed about a service. A new key or address
    /// is tried first, so a mistake never replaces one that works.
    func saveOnline(_ o: ModelsContent.Online, newKey: String?) async -> String? {
        let old = content.online.first { $0.account == o.account }
        do {
            if !o.isPlan, newKey != nil || old?.address != o.address {
                guard let newKey else { return "Paste the key for the new address too." }
                _ = try await client.checkOnline(provider: o.provider, baseURL: o.address, key: newKey)
            }
            try await client.saveCloud(name: o.name == old?.name ? nil : o.name, baseURL: o.isPlan ? nil : o.address,
                                       models: o.models, apiKey: newKey, account: o.account)
            await reload()
            return nil
        } catch GatewayError.refused(_, let msg) {
            return msg.prefix(1).uppercased() + msg.dropFirst()
        } catch {
            return "Trace Engine needs to be on to save this."
        }
    }

    /// The Models view, for embedding in setup and Settings. It is the same
    /// view as the window's, so the two cannot drift apart.
    func embeddedView(engine: AnyView? = nil, tryIt: (() -> Void)? = nil) -> some View {
        var actions = makeActions()
        actions.tryIt = tryIt
        return ModelsRoot(controller: self, actions: actions, engine: engine)
    }

    func show() {
        let actions = makeActions()
        let w = window ?? {
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 520, height: 520),
                             styleMask: [.titled, .closable, .resizable], backing: .buffered, defer: false)
            w.title = "Models"
            w.isReleasedWhenClosed = false
            return w
        }()
        w.contentView = NSHostingView(rootView: ModelsRoot(controller: self, actions: actions))
        w.center()
        NSApp.activate()
        w.makeKeyAndOrderFront(nil)
        window = w
        Task { await reload() }
    }

    /// This Mac's memory, read from the gateway if not known yet.
    func memoryForSearch() async -> Int {
        if content.memoryGB == 0, let info = try? await client.system() {
            content.memoryGB = info.system.memoryGB
            content.recommended = info.choices
        }
        return max(content.memoryGB, 8)
    }

    func reload() async {
        if let models = try? await client.models() { content.installed = models }
        let chosen = (try? await client.status())?.chosenModel
        if let c = try? await client.cloudSettings() {
            let list = c.accounts.filter(\.usable).map { acct in
                ModelsContent.Online(account: acct.id, provider: acct.provider, name: acct.name, address: acct.baseURL,
                                     models: acct.models, inUse: acct.models.first { chosen == "cloud/\(acct.id)/\($0)" })
            }
            content.online = list
            content.onlineEnabled = c.enabled
            content.onlineAsks = !c.sendWithoutAsking
            content.sent = list.isEmpty ? [] : ((try? await client.cloudLog()) ?? [])
        } else {
            content.online = []
            content.sent = []
        }
        if let info = try? await client.system() {
            content.recommended = info.choices
            content.memoryGB = info.system.memoryGB
            content.suitsThisMac = info.recommended?.name
        }
        // What the other computers have that this Mac doesn't.
        let here = Set(content.installed.map(\.name))
        content.elsewhere = ((try? await client.pool())?.members ?? []).compactMap { m in
            guard let s = m.status, !s.away else { return nil }
            let models = s.models.filter { !here.contains($0) }.sorted()
            return models.isEmpty ? nil : .init(id: m.id, computer: m.name, models: models, waiting: s.waitingText)
        }
        // Also while its computer is asleep: it is still the one chosen.
        content.elsewhereInUse = chosen.flatMap { c in here.contains(c) || c.hasPrefix("cloud/") || c.hasPrefix("bigger/") ? nil : c }
        content.bigger = (try? await client.bigger()) ?? BiggerModels()
        followBigger()
        let names = content.installed.map(\.name) + content.recommended.map(\.name)
        if !names.isEmpty, let found = try? await client.modelsWhere(names) { content.whereRuns = found }
        onChange()
    }

    private func makeDefault(_ m: InstalledModel) {
        Task {
            try? await client.setDefaultModel(m.name)
            await reload()
        }
    }

    private func remove(_ m: InstalledModel) {
        let alert = NSAlert()
        alert.messageText = "Remove \(m.name)?"
        alert.informativeText = "It is deleted from this Mac and frees \(m.sizeText). Apps using it will need another model."
        alert.addButton(withTitle: "Remove")
        alert.addButton(withTitle: "Cancel")
        alert.buttons.first?.hasDestructiveAction = true
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        Task {
            do { try await client.deleteModel(m.name) } catch { content.job = .failed("Could not remove \(m.name).") }
            await reload()
        }
    }

    /// The first model on a Mac becomes the one in use when it is done.
    private func download(_ name: String) {
        downloads.start(name, makeDefault: content.installed.isEmpty)
    }

    private func chooseFile() {
        let panel = NSOpenPanel()
        panel.message = "Choose a model file"
        panel.allowedContentTypes = [UTType(filenameExtension: "gguf") ?? .data]
        panel.allowsMultipleSelection = false
        guard panel.runModal() == .OK, let url = panel.url else { return }
        let name = Self.modelName(from: url)
        run(title: "Adding \(url.lastPathComponent)", done: "\(name) is ready.",
            stream: client.importModel(path: url.path, name: name))
    }

    /// "Llama-3.2-1B-Instruct-Q4_K_M.gguf" → "llama-3.2-1b-instruct-q4_k_m:latest".
    static func modelName(from url: URL) -> String {
        let base = url.deletingPathExtension().lastPathComponent.lowercased()
        let cleaned = base.map { c -> Character in
            c.isLetter || c.isNumber || c == "." || c == "_" || c == "-" ? c : "-"
        }
        let s = String(cleaned).trimmingCharacters(in: CharacterSet(charactersIn: "-._"))
        return (s.isEmpty ? "my-model" : String(s.prefix(100))) + ":latest"
    }

    private func run(title: String, done: String, stream: AsyncThrowingStream<PullEvent, Error>) {
        job?.cancel()
        content.job = .running(title: title, percent: 0, status: "Starting")
        job = Task { [weak self] in
            guard let self else { return }
            do {
                for try await ev in stream {
                    if let err = ev.error { content.job = .failed(err); return }
                    if ev.done == true { break }
                    content.job = .running(title: title, percent: ev.percent ?? 0, status: Self.friendly(ev.status))
                }
                content.job = .finished(done)
                await reload()
            } catch {
                if Task.isCancelled { content.job = .idle; return }
                if case GatewayError.refused(_, let msg) = error { content.job = .failed(msg) }
                else { content.job = .failed("It stopped. Check the connection and try again.") }
            }
        }
    }

    private static func friendly(_ status: String?) -> String {
        switch status ?? "" {
        case "checking": "Checking the file"
        case "copying": "Adding it to your models"
        case "preparing": "Getting it ready"
        case let s where s.hasPrefix("pulling") && s != "pulling manifest": "Downloading"
        case let s where s.contains("verifying"): "Checking the download"
        case let s where s.contains("writing"): "Saving"
        default: "Starting"
        }
    }

    private func cancel() {
        if downloads.isRunning { downloads.cancel() }
        job?.cancel()
        content.job = .idle
    }
}

struct ModelsRoot: View {
    let controller: ModelsController
    let actions: ModelsActions
    var engine: AnyView?
    var body: some View { ModelsView(content: shown, actions: actions, engine: engine) }

    /// File imports run here; downloads come from the shared Downloads.
    private var shown: ModelsContent {
        var c = controller.content
        if case .running = c.job { return c }
        let d = controller.downloads
        if let job = d.job {
            c.job = .running(title: "Downloading \(job.model)", percent: job.percent, status: job.status)
        } else if let failure = d.failure, c.job == .idle {
            c.job = .failed(failure)
        } else if let done = d.finished, c.job == .idle {
            c.job = .finished("\(done) is ready.")
        }
        return c
    }
}
