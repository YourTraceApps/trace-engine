import AppKit
import Observation
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// Runs the setup window: shown on first launch, and again from the menu
/// when no model is ready.
@MainActor
@Observable
final class SetupController {
    private static let doneKey = "setupDone"

    var content = SetupContent(step: .welcome, mac: nil, ollama: .checking, recommended: nil,
                               installed: [], selected: nil, download: .idle)
    @ObservationIgnored private var choices: [ModelChoice] = []
    @ObservationIgnored private var picksTask: Task<Void, Never>?
    @ObservationIgnored private let client: AdminClient
    @ObservationIgnored let downloads: Downloads
    @ObservationIgnored private var window: NSWindow?
    @ObservationIgnored private var pollTask: Task<Void, Never>?

    /// The Models window's controller: setup's model step is its view.
    @ObservationIgnored weak var models: ModelsController?
    /// The computers step is the same live list as Settings › Computers.
    @ObservationIgnored weak var computers: ComputersController?
    /// The apps step shows the same choices as Settings › Apps.
    @ObservationIgnored weak var apps: AppsController?

    init(client: AdminClient, downloads: Downloads) {
        self.client = client
        self.downloads = downloads
    }

    var isDone: Bool { UserDefaults.standard.bool(forKey: Self.doneKey) }

    /// Opens the window, starting from the first step that still needs doing.
    func show(at step: SetupContent.Step = .welcome) {
        content.step = step
        content.download = .idle
        content.neededOllama = step == .ollama
        var actions = SetupActions(
            next: { [weak self] in self?.next() },
            getOllama: { [weak self] in Task { try? await self?.client.installEngine() } },
            openOllama: { [weak self] in self?.openOllama() },
            select: { [weak self] p in self?.content.selected = p },
            chooseUse: { [weak self] u in self?.chooseUse(u) },
            downloadLink: { [weak self] name in self?.downloadLink(name) },
            download: { [weak self] in self?.startDownload() },
            cancelDownload: { [weak self] in self?.cancelDownload() },
            finish: { [weak self] in self?.finish() })
        actions.back = { [weak self] in self?.back() }
        actions.skipAI = { [weak self] in self?.content.step = .ready }
        let root = SetupRoot(controller: self, actions: actions, modelsView: nil,
                             computersView: computers.map { AnyView(SetupComputers(computers: $0)) },
                             appsView: computers.flatMap { c in apps.map { AnyView(SetupApps(apps: $0, computers: c)) } })
        let w = window ?? {
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 560, height: 580),
                             styleMask: [.titled, .closable, .fullSizeContentView], backing: .buffered, defer: false)
            w.titlebarAppearsTransparent = true
            w.titleVisibility = .hidden
            w.isReleasedWhenClosed = false
            return w
        }()
        w.contentView = NSHostingView(rootView: root)
        w.center()
        NSApp.activate()
        w.makeKeyAndOrderFront(nil)
        window = w
        startPolling()
        Task { await loadSystem() }
    }

    private func loadSystem() async {
        for _ in 0..<20 {
            if let info = try? await client.system() {
                content.mac = info.system
                choices = info.choices
                content.recommended = info.recommended
                chooseUse(content.useCase)
                return
            }
            try? await Task.sleep(for: .milliseconds(500))
        }
    }

    /// Keeps Ollama's state and the installed models fresh while the window
    /// is open, and moves past the Ollama step by itself once it answers.
    private func startPolling() {
        pollTask?.cancel()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                await self?.poll()
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }

    private func poll() async {
        guard let status = try? await client.status() else { content.ollama = .checking; return }
        if status.ollama.ok {
            content.ollama = .ready
        } else {
            content.ollama = switch status.ollama.code {
            case "ollama_not_installed": .notInstalled
            case "ollama_too_old": .tooOld(status.ollama.message?.split(separator: " ").dropFirst().first.map(String.init) ?? "")
            default: .notRunning
            }
        }
        content.installed = Set(status.models)
        if let e = try? await client.engine() { content.engine = e }
        if content.step == .ollama && content.ollama == .ready { content.step = .model }
    }

    private func next() {
        switch content.step {
        case .welcome: content.step = .computers
        case .computers: if hasComputers { content.step = .apps } else { toAI() }
        case .apps: toAI()
        case .ollama: content.step = .model
        case .model: content.step = .ready
        case .ready: finish()
        }
    }

    private func toAI() {
        if content.ollama == .ready {
            content.step = .model
        } else {
            content.neededOllama = true
            content.step = .ollama
        }
    }

    var hasComputers: Bool { computers?.pool?.members.isEmpty == false }

    private func back() {
        let before: SetupContent.Step = hasComputers ? .apps : .computers
        switch content.step {
        case .computers: content.step = .welcome
        case .apps: content.step = .computers
        case .ollama: content.step = before
        case .model: content.step = content.neededOllama && content.ollama != .ready ? .ollama : before
        case .ready: content.step = .model
        case .welcome: break
        }
    }

    private func openOllama() {
        if let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: "com.electron.ollama")
            ?? NSWorkspace.shared.urlForApplication(withBundleIdentifier: "ai.ollama.app") {
            NSWorkspace.shared.openApplication(at: url, configuration: .init())
        } else {
            NSWorkspace.shared.open(URL(fileURLWithPath: "/Applications/Ollama.app"))
        }
    }

    /// Fills the list for a use: Trace's own tested choices for everyday
    /// chat, the best fitting Hugging Face finds from trusted publishers for
    /// the rest.
    private func chooseUse(_ use: UseCase) {
        content.useCase = use
        picksTask?.cancel()
        let memory = content.mac?.memoryGB ?? 16
        if use == .chat {
            let picks = choices.filter { memory >= $0.minMemoryGB }.map { c in
                ModelPick(title: "\(c.tier) · \(c.name)", detail: c.note, pullName: c.name, approxGB: c.sizeGB,
                          badge: c.name == content.recommended?.name ? "Suits this Mac" : nil)
            }
            content.picks = picks
            content.picksLoading = false
            content.selected = picks.first
            return
        }
        content.picks = []
        content.selected = nil
        content.picksLoading = true
        picksTask = Task { [weak self] in
            let found = (try? await ModelSearch().search(use.searchWords, memoryGB: memory)) ?? []
            guard let self, !Task.isCancelled else { return }
            let picks = found.filter { $0.fits(memoryGB: memory) }.prefix(3).enumerated().map { i, m in
                ModelPick(title: m.title,
                          detail: String(format: "%@ · %.0fB · about %.1f GB · %@ downloads", m.publisher, m.paramsB, m.approxGB,
                                         m.downloads.formatted(.number.notation(.compactName))),
                          pullName: m.pullName, approxGB: m.approxGB, badge: i == 0 ? "Most used" : nil)
            }
            content.picks = Array(picks)
            content.selected = content.picks.first
            content.picksLoading = false
        }
    }

    private func downloadLink(_ name: String) {
        let pick = ModelPick(title: name, detail: "From your link", pullName: name, approxGB: 0, badge: nil)
        content.picks.insert(pick, at: 0)
        content.selected = pick
        startDownload()
    }

    /// Starts the chosen model downloading in the background. Setup can
    /// carry on; the menu shows progress, and the model becomes the default
    /// when it is done.
    private func startDownload() {
        guard let choice = content.selected else { return }
        if content.ollama == .ready {
            downloads.start(choice.pullName, makeDefault: true)
        } else {
            // The engine is still setting up: the gateway queues it.
            content.queuedModel = choice.pullName
            Task { try? await client.backgroundDownload(choice.pullName, makeDefault: true) }
        }
    }

    private func cancelDownload() {
        downloads.cancel()
    }

    /// Called when setup finishes for the first time.
    @ObservationIgnored var onFirstFinish: () -> Void = {}

    private func finish() {
        if !isDone { onFirstFinish() }
        UserDefaults.standard.set(true, forKey: Self.doneKey)
        pollTask?.cancel()
        window?.orderOut(nil)
    }
}

/// Re-renders the setup view whenever the controller's content changes.
private struct SetupRoot: View {
    let controller: SetupController
    let actions: SetupActions
    let modelsView: AnyView?
    let computersView: AnyView?
    let appsView: AnyView?
    var body: some View {
        SetupView(content: shown, actions: actions, modelsView: modelsView, computersView: computersView, appsView: appsView)
    }

    /// The content with the shared download's state folded in.
    private var shown: SetupContent {
        var c = controller.content
        c.hasComputers = controller.hasComputers
        let d = controller.downloads
        if let job = d.job {
            c.download = job.status == "Getting it ready" ? .preparing
                : .running(percent: job.percent, status: job.status)
            c.downloadingModel = job.model
        } else if let failure = d.failure {
            c.download = .failed(failure)
        } else {
            c.download = .idle
        }
        if let done = d.finished { c.installed.insert(done) }
        return c
    }
}
