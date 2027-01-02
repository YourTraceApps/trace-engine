import AppKit
import Foundation
import Observation
import ServiceManagement
import TraceEngineCore
import TraceEngineUI

/// Starts the gateway (unless one is already running), polls it, and holds
/// what the menu and the approval window show.
@MainActor
@Observable
final class AppState {
    let folder = StateFolder.standard
    let client: AdminClient

    private(set) var gatewayUp = false
    private(set) var status: Status?
    private(set) var apps: [ConnectedApp] = []
    private(set) var models: [InstalledModel] = []
    private(set) var mac: SystemInfo.Mac?
    private(set) var engine = EngineState()
    private(set) var pool: PoolState?
    /// Jobs given to this Mac, newest first.
    private(set) var jobList: [Job] = []
    /// Set for previews, which must never show the person's own activity.
    private var sampled = false
    /// What the Activity page shows, and the stretch and app it looks at.
    private(set) var history: ActivityHistory?
    var stretch: Stretch = .today { didSet { if stretch != oldValue { loadHistory() } } }
    var historyApp: String? { didSet { if historyApp != oldValue { loadHistory() } } }
    /// What apps asked lately, newest first.
    private(set) var requests: [RecentRequest] = []
    var settingsTab: SettingsTab = .computers
    /// Opens Settings without the menu, once the menu bar icon exists.
    @ObservationIgnored var showSettings: () -> Void = {}
    var isStopped: Bool { stopped }
    /// The user turned Trace Engine off with the switch.
    private(set) var stopped = false
    private(set) var pending: [PendingRequest] = []
    /// Questions waiting to go to an online model.
    private(set) var cloudPending: [CloudQuestion] = []
    /// Online settings, for the menu's model list.
    private(set) var cloud: CloudSettings?
    private(set) var startError: String?

    /// The gateway process this app started, if it started one.
    private var process: Process?
    private var pollTask: Task<Void, Never>?
    private let approval = ApprovalPanel()
    private let cloudPanel = CloudPanel()
    private let connectPanel = ConnectPanel()
    let setup: SetupController
    let modelsWindow: ModelsController
    let downloads: Downloads
    let tryWindow = TryController()
    let computers: ComputersController
    /// Every app on the person's computers, and where each runs.
    let everyApp: AppsController

    init() {
        let client = AdminClient(folder: folder)
        self.client = client
        downloads = Downloads(client: client)
        computers = ComputersController(client: client)
        everyApp = AppsController(client: client, folder: folder)
        setup = SetupController(client: client, downloads: downloads)
        modelsWindow = ModelsController(client: client, downloads: downloads)
        setup.models = modelsWindow
        setup.computers = computers
        setup.apps = everyApp
        computers.gateway = { [weak self] in self?.gatewayBinary }
        approval.state = self
        cloudPanel.state = self
        connectPanel.state = self
        modelsWindow.onChange = { [weak self] in Task { await self?.refresh() } }
        downloads.onFinish = { [weak self] _ in Task { await self?.refresh(); await self?.modelsWindow.reload() } }
    }

    // MARK: Gateway process

    /// The bundled gateway, or a path from TRACE_ENGINE_GATEWAYD for development.
    var gatewayBinary: URL? {
        if let path = ProcessInfo.processInfo.environment["TRACE_ENGINE_GATEWAYD"] {
            return URL(fileURLWithPath: path)
        }
        return Bundle.main.url(forAuxiliaryExecutable: "gatewayd")
    }

    /// Open at Login is on by default: turned on once, at first launch.
    /// If the person turns it off later, it stays off.
    private func applyLoginDefault() {
        let key = "loginDefaultApplied"
        guard !UserDefaults.standard.bool(forKey: key) else { return }
        UserDefaults.standard.set(true, forKey: key)
        setOpensAtLogin(true)
    }

    func start() {
        applyLoginDefault()
        folder.stopLeftoverGateway()
        if !folder.gatewayRunning() {
            launchGateway()
        }
        Task { [weak self] in
            try? await Task.sleep(for: .seconds(2)) // let the gateway start
            self?.downloads.resumeUnfinished()
        }
        if !setup.isDone {
            Task { [weak self] in
                try? await Task.sleep(for: .seconds(1)) // let the gateway start
                self?.setup.show()
            }
        }
        everyApp.start()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                await self?.refresh()
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }

    private func launchGateway() {
        guard let binary = gatewayBinary else {
            startError = "The gateway is missing from the app."
            return
        }
        try? FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true,
                                                 attributes: [.posixPermissions: 0o700])
        let log = folder.url.appendingPathComponent("gateway.log")
        // A new log once this one is big. The one before is kept.
        if let size = (try? FileManager.default.attributesOfItem(atPath: log.path))?[.size] as? Int, size > 10 << 20 {
            let old = folder.url.appendingPathComponent("gateway.log.old")
            try? FileManager.default.removeItem(at: old)
            try? FileManager.default.moveItem(at: log, to: old)
        }
        if !FileManager.default.fileExists(atPath: log.path) {
            FileManager.default.createFile(atPath: log.path, contents: nil, attributes: [.posixPermissions: 0o600])
        }
        let p = Process()
        p.executableURL = binary
        if let handle = try? FileHandle(forWritingTo: log) {
            handle.seekToEndOfFile()
            p.standardOutput = handle
            p.standardError = handle
        }
        do {
            try p.run()
            process = p
            startError = nil
        } catch {
            startError = "The gateway could not start: \(error.localizedDescription)"
        }
    }

    /// Stops the gateway if this app started it.
    func stop() {
        pollTask?.cancel()
        everyApp.stop()
        guard let p = process, p.isRunning else { return }
        p.terminate()
        p.waitUntilExit()
    }

    // MARK: Polling

    func refresh() async {
        do {
            async let s = client.status()
            async let a = client.apps()
            async let q = client.pending()
            let (status, apps, pending) = try await (s, a, q)
            self.status = status
            self.models = status.ollama.ok ? ((try? await client.models()) ?? []) : []
            if mac == nil { mac = (try? await client.system())?.system }
            if let e = try? await client.engine() { engine = e }
            self.apps = apps.filter { !$0.revoked }
            self.pending = pending
            self.cloudPending = (try? await client.cloudPending()) ?? []
            self.cloud = try? await client.cloudSettings()
            self.pool = try? await client.pool()
            self.jobList = (try? await client.jobs()) ?? []
            self.requests = (try? await client.requests()) ?? []
            await readHistory()
            gatewayUp = true
        } catch {
            gatewayUp = false
            pending = []
            cloudPending = []
        }
        approval.update(pending.first)
        // An app approval comes first; a question waits behind it.
        cloudPanel.update(pending.isEmpty ? cloudPending.first : nil)
        connectPanel.update(gatewayUp ? pool : nil)
    }

    // MARK: Actions

    /// The person's answer to another computer asking to connect.
    func answerConnect(code: String, yes: Bool) {
        Task {
            if yes { try? await client.confirmJoin(code: code) } else { try? await client.rejectJoin() }
            await refresh()
        }
    }

    /// Sample jobs, for the preview tool.
    func sample(_ jobs: [Job], _ pool: PoolState, _ apps: [ConnectedApp], _ history: ActivityHistory? = nil, _ stretch: Stretch = .week, _ requests: [RecentRequest] = []) {
        sampled = true
        self.requests = requests
        self.history = history; if history != nil { self.stretch = stretch }
        jobList = jobs; self.pool = pool; self.apps = apps }

    private func readHistory() async {
        let (s, a) = (stretch, historyApp)
        guard let h = try? await client.activity(s, app: a), s == stretch, a == historyApp else { return }
        history = h
    }

    private func loadHistory() {
        guard !sampled else { return }
        Task { await readHistory() }
    }

    func clearHistory() {
        Task { try? await client.clearActivity(); await refresh() }
    }

    func stopJob(_ job: Job) {
        Task { try? await client.stopJob(job.id); await refresh() }
    }

    func decide(_ request: PendingRequest, approve: Bool) {
        Task {
            if approve {
                try? await client.approve(request.userCode)
            } else {
                try? await client.deny(request.userCode)
            }
            await refresh()
        }
    }

    func chooseOnline(_ model: String) {
        Task {
            try? await client.setDefaultModel(model)
            await refresh()
            await modelsWindow.reload()
        }
    }

    /// The model apps get, as General shows it: an online one by its service.
    var modelInUseText: String {
        if let chosen = status?.chosenModel, chosen.hasPrefix("cloud/") {
            let parts = chosen.dropFirst(6).split(separator: "/", maxSplits: 1).map(String.init)
            let acct = cloud?.accounts.first { $0.id == parts.first }
            return "\(acct?.name ?? "Online") · \(parts.last ?? "") (online)"
        }
        if let chosen = status?.chosenModel, chosen.hasPrefix("bigger/") { return String(chosen.dropFirst(7)) }
        return status?.chosenModel ?? models.first(where: \.isDefault)?.name ?? "None yet"
    }

    func decideCloud(_ question: CloudQuestion, send: Bool) {
        Task {
            try? await client.decideCloud(question.id, send: send)
            await refresh()
        }
    }

    // MARK: Open at login

    /// Whether Trace Engine opens when you log in. Connected apps only work
    /// while it runs, so this is on by default once setup finishes.
    var opensAtLogin: Bool { SMAppService.mainApp.status == .enabled }
    private(set) var loginItemError: String?

    func setOpensAtLogin(_ on: Bool) {
        do {
            if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
            loginItemError = nil
        } catch {
            loginItemError = "macOS didn't allow it. Check System Settings › General › Login Items."
        }
        loginTick += 1 // SMAppService is not observable; nudge the menu
    }

    /// Bumped to make the menu re-read opensAtLogin.
    private(set) var loginTick = 0

    func chooseModel(_ m: InstalledModel) {
        Task {
            try? await client.setDefaultModel(m.name)
            await refresh()
            await modelsWindow.reload()
        }
    }

    /// Pauses or resumes taking work for the other computers.
    func setSharingPaused(_ paused: Bool) {
        Task {
            if paused { try? await client.pauseSharing() } else { try? await client.resumeSharing() }
            await refresh()
        }
    }

    /// The switch in the menu: stops or starts the gateway. Apps get no
    /// answer while it is off.
    func setRunning(_ on: Bool) {
        if on {
            stopped = false
            if !folder.gatewayRunning() { launchGateway() }
        } else {
            stopped = true
            if let p = process, p.isRunning {
                p.terminate()
                p.waitUntilExit()
            } else if let rf = folder.runFile(), folder.gatewayRunning() {
                kill(rf.pid, SIGTERM)
            }
            process = nil
            gatewayUp = false
        }
    }

    func installEngine() {
        Task { try? await client.installEngine(); await refresh() }
    }

    func addApp(named name: String) async throws -> NewApp {
        let app = try await client.addApp(named: name)
        // The key is shown at once: a refresh can take a while.
        Task { await refresh() }
        return app
    }

    func remove(_ app: ConnectedApp) {
        Task {
            if let phone = app.id.dropPrefixIfPresent(Self.phonePrefix) {
                try? await client.removePhone(phone)
            } else {
                try? await client.revoke(app.id)
            }
            await refresh()
        }
    }

    private static let phonePrefix = "phone:"

    /// Connected apps, with each paired phone or laptop as "Trace Chat · its
    /// name": people look for Trace Chat here, not only under Computers.
    var connectedApps: [ConnectedApp] {
        let phones = (pool?.phones ?? []).map { p in
            ConnectedApp(id: Self.phonePrefix + p.id, appName: "Trace Chat · \(p.name)", createdAt: p.addedAt ?? Date(),
                         lastUsedAt: nil, revoked: false, usage: .init(requests: 0, promptTokens: 0, completionTokens: 0))
        }
        return apps + phones
    }

    // MARK: What the menu says

    var menuContent: MenuContent {
        let engine: MenuContent.Engine =
            if stopped { .stopped }
            else if let startError { .off(startError) }
            else if gatewayUp { .on }
            else { .starting }
        var problem: String?
        if gatewayUp, let status {
            if !status.ollama.ok {
                problem = status.ollama.message ?? "The AI engine isn't ready. Open Settings to set it up."
            } else if models.isEmpty {
                problem = "Download a model to get started."
            }
        }
        var content = MenuContent(engine: engine, models: models, problem: problem, apps: connectedApps, pendingCount: pending.count)
        // Asked for once, by having a model: from then on a missing one is news.
        if !models.isEmpty { UserDefaults.standard.set(true, forKey: "usesAI") }
        content.usesAI = UserDefaults.standard.bool(forKey: "usesAI")
        content.moved = everyApp.rules.filter { key, r in r.local != nil || everyApp.looking || everyApp.apps.contains { $0.id == key } }.sorted { $0.value.name.localizedStandardCompare($1.value.name) == .orderedAscending }
            .map { key, r in .init(key: key, name: r.name, computer: r.computerName, icon: everyApp.icon(key)) }
        _ = loginTick
        content.opensAtLogin = opensAtLogin
        if let job = downloads.job {
            content.download = .init(model: job.model, percent: job.percent, status: job.status)
        }
        if let c = cloud, c.enabled {
            content.online = c.accounts.filter(\.usable).flatMap { acct in
                acct.models.map { m in
                    let model = "cloud/\(acct.id)/\(m)"
                    return MenuContent.Online(model: model, title: acct.name.isEmpty ? "Online" : acct.name,
                                              detail: m == "default" ? "its usual model" : m,
                                              inUse: status?.chosenModel == model, asks: !c.sendWithoutAsking)
                }
            }
        }
        if gatewayUp {
            content.lastAnswer = pool?.lastAnswerLine(thisComputer: "This Mac")
            content.fallbackNote = pool?.fallbackNote
            content.computers = pool.map { Together($0) }
            if let pool, !pool.members.isEmpty { content.sharingPaused = pool.paused }
        }
        return content
    }
}

private extension String {
    func dropPrefixIfPresent(_ p: String) -> String? { hasPrefix(p) ? String(dropFirst(p.count)) : nil }
}
