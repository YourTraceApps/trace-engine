import SwiftUI
import TraceEngineCore

/// Everything the setup window shows. The app fills it from the gateway; the
/// preview tool fills it with samples.
public struct SetupContent {
    public enum Step: Int, CaseIterable { case welcome, computers, apps, ollama, model, ready }

    public enum OllamaState: Equatable {
        case checking, ready, notInstalled, notRunning, tooOld(String)
    }

    public enum Download: Equatable {
        case idle
        case running(percent: Double, status: String)
        case preparing
        case failed(String)
        case finished
    }

    public var step: Step
    public var mac: SystemInfo.Mac?
    public var ollama: OllamaState
    /// The strongest built-in choice that fits, for the welcome line.
    public var recommended: ModelChoice?
    public var useCase: UseCase
    public var picks: [ModelPick]
    public var picksLoading: Bool
    public var installed: Set<String>
    public var selected: ModelPick?
    public var download: Download
    /// True once setup has had to show the Ollama step. Until then it is
    /// left out of the progress dots, so people who already run Ollama
    /// never see a step they skipped.
    public var neededOllama: Bool = false
    /// Whether another computer is connected. Without one there is nowhere to
    /// move an app to, so that step is left out.
    public var hasComputers = false
    /// The model downloading in the background, if any.
    public var downloadingModel: String?
    /// Trace Engine's own copy of Ollama.
    public var engine = EngineState()
    /// A model waiting for the AI engine, chosen during setup.
    public var queuedModel: String?

    public init(step: Step, mac: SystemInfo.Mac?, ollama: OllamaState, recommended: ModelChoice?,
                useCase: UseCase = .chat, picks: [ModelPick] = [], picksLoading: Bool = false,
                installed: Set<String>, selected: ModelPick?, download: Download) {
        self.step = step
        self.mac = mac
        self.ollama = ollama
        self.recommended = recommended
        self.useCase = useCase
        self.picks = picks
        self.picksLoading = picksLoading
        self.installed = installed
        self.selected = selected
        self.download = download
    }
}

/// A model offered in setup: one of Trace's own choices, or a Hugging Face find.
public struct ModelPick: Identifiable, Equatable, Sendable {
    public let title: String
    public let detail: String
    /// What Ollama downloads.
    public let pullName: String
    public let approxGB: Double
    public let badge: String?
    public var id: String { pullName }

    public init(title: String, detail: String, pullName: String, approxGB: Double, badge: String?) {
        self.title = title
        self.detail = detail
        self.pullName = pullName
        self.approxGB = approxGB
        self.badge = badge
    }
}

/// What the setup window can ask the app to do.
public struct SetupActions {
    public var next: () -> Void
    public var back: () -> Void = {}
    /// Leaves AI models for later and goes to the last step.
    public var skipAI: () -> Void = {}
    public var getOllama: () -> Void
    public var openOllama: () -> Void
    public var select: (ModelPick) -> Void
    public var chooseUse: (UseCase) -> Void
    public var downloadLink: (String) -> Void
    public var download: () -> Void
    public var cancelDownload: () -> Void
    public var finish: () -> Void

    public init(next: @escaping () -> Void, getOllama: @escaping () -> Void, openOllama: @escaping () -> Void,
                select: @escaping (ModelPick) -> Void, chooseUse: @escaping (UseCase) -> Void,
                downloadLink: @escaping (String) -> Void, download: @escaping () -> Void,
                cancelDownload: @escaping () -> Void, finish: @escaping () -> Void) {
        self.next = next
        self.getOllama = getOllama
        self.openOllama = openOllama
        self.select = select
        self.chooseUse = chooseUse
        self.downloadLink = downloadLink
        self.download = download
        self.cancelDownload = cancelDownload
        self.finish = finish
    }
}

public struct SetupView: View {
    let content: SetupContent
    let actions: SetupActions
    /// The Models view, shown as the model step, so setup and the Models
    /// window are the same thing. Without it (previews) setup shows its own.
    let modelsView: AnyView?
    /// The live list of computers on the network.
    let computersView: AnyView?
    /// Apps to move to the computer just connected, and its storage.
    let appsView: AnyView?
    @State private var link = ""
    @State private var showMore = false

    public init(content: SetupContent, actions: SetupActions, modelsView: AnyView? = nil, computersView: AnyView? = nil, appsView: AnyView? = nil) {
        self.appsView = appsView
        self.computersView = computersView
        self.content = content
        self.actions = actions
        self.modelsView = modelsView
    }

    public var body: some View {
        VStack(spacing: 0) {
            header
                .padding(.top, 28)
                .padding(.bottom, 8)
            Group {
                switch content.step {
                case .welcome: welcome
                case .computers: computersView ?? AnyView(EmptyView())
                case .apps: appsView ?? AnyView(EmptyView())
                case .ollama: ollama
                case .model: if let modelsView { modelsView } else { model }
                case .ready: ready
                }
            }
            .frame(maxHeight: .infinity, alignment: .top)
            Divider()
            footer
                .padding(.horizontal, 20)
                .padding(.vertical, 14)
        }
        .frame(width: 560, height: 580)
    }

    // MARK: Frame shared by every step

    private var visibleSteps: [SetupContent.Step] {
        SetupContent.Step.allCases.filter { ($0 != .ollama || content.neededOllama) && ($0 != .apps || content.hasComputers) }
    }

    private var header: some View {
        VStack(spacing: 6) {
            if content.step == .welcome || content.step == .ready, let icon = Artwork.appIcon {
                Image(nsImage: icon).resizable().interpolation(.high).frame(width: 72, height: 72)
            }
            Text(stepTitle).font(.system(size: 20, weight: .bold)).padding(.top, 4)
            Text(stepSubtitle)
                .font(.system(size: 13))
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: 420)
        }
    }

    private var stepTitle: String {
        switch content.step {
        case .welcome: "Welcome to Trace Engine"
        case .computers: "Connect Your Computers"
        case .apps: "Move Your First Apps"
        case .ollama: "Use AI Models Too?"
        case .model: "Choose an AI Model"
        case .ready: "You're All Set"
        }
    }

    private var stepSubtitle: String {
        switch content.step {
        case .welcome: "Everything your other computers have, on this one."
        case .computers: "A Mac mini, an old laptop, a PC or a server. It gives this Mac its apps, storage and power."
        case .apps: "They open in a window here, as they always did, but use the other computer's memory and processor."
        case .ollama: "Your computers can also run private AI for your apps. It needs a free AI engine, set up for you here."
        case .model: content.selected.map(isInstalled) == true
            ? "This one suits this Mac, and it's already installed. Add others any time in Settings."
            : "Optional. This one suits this Mac, and you can add others any time in Settings."
        case .ready: isDownloading
            ? "Your model is still downloading. You can close this; the menu shows its progress."
            : "Trace Engine is running in your menu bar."
        }
    }

    private var footer: some View {
        HStack {
            if let i = visibleSteps.firstIndex(of: content.step) {
                Text("Step \(i + 1) of \(visibleSteps.count)").font(.system(size: 12)).foregroundStyle(.secondary)
            }
            Spacer()
            if content.step == .model && isDownloading && modelsView == nil {
                Button("Cancel Download", action: actions.cancelDownload)
            } else if content.step != .welcome && content.step != .ready {
                Button("Back", action: actions.back)
            }
            if content.step == .model, !isDownloading, let s = content.selected, !isInstalled(s), content.queuedModel != s.pullName {
                Button("Not Now", action: actions.skipAI)
            }
            primaryButton
        }
        .controlSize(.large)
    }

    @ViewBuilder private var primaryButton: some View {
        switch content.step {
        case .welcome:
            Button("Continue", action: actions.next).keyboardShortcut(.defaultAction)
        case .computers:
            Button(content.hasComputers ? "Continue" : "Skip for Now", action: actions.next).keyboardShortcut(.defaultAction)
        case .apps:
            Button("Continue", action: actions.next).keyboardShortcut(.defaultAction)
        case .ollama:
            // Never wait here: the engine carries on in the background.
            if content.ollama == .ready || content.engine.active || content.engine.installed {
                Button("Continue", action: actions.next).keyboardShortcut(.defaultAction)
            } else {
                Button("Not Now", action: actions.skipAI)
            }
        case .model where modelsView != nil:
            Button(content.installed.isEmpty && !isDownloading ? "Skip for Now" : "Continue", action: actions.next)
                .keyboardShortcut(.defaultAction)
        case .model:
            switch content.download {
            case .running, .preparing:
                // The download carries on in the background.
                Button("Continue", action: actions.next).keyboardShortcut(.defaultAction)
            default:
                if let s = content.selected, !isInstalled(s), content.queuedModel != s.pullName {
                    Button(s.approxGB > 0 ? "Download · \(size(s.approxGB))" : "Download", action: actions.download)
                        .keyboardShortcut(.defaultAction)
                } else {
                    Button("Continue", action: actions.next).keyboardShortcut(.defaultAction)
                }
            }
        case .ready:
            Button("Done", action: actions.finish).keyboardShortcut(.defaultAction)
        }
    }

    // MARK: Steps

    private var welcome: some View {
        Form {
            point("macwindow.on.rectangle", "Run apps on another computer", "They open in a window here and leave this Mac's memory free.")
            point("externaldrive", "Keep files on another computer", "Its storage opens in Finder, like a drive.")
            point("square.stack.3d.up", "Share bigger work", "Private AI and long jobs run on whichever computers are free.")
            if let mac = content.mac {
                LabeledContent("This Mac brings", value: "\(mac.chip) · \(mac.memoryGB) GB of memory")
            }
        }
        .formStyle(.grouped)
        .scrollDisabled(true)
    }

    private func point(_ symbol: String, _ title: String, _ sub: String) -> some View {
        HStack(spacing: 14) {
            Image(systemName: symbol).font(.system(size: 18)).foregroundStyle(Color.accentColor).frame(width: 34)
            VStack(alignment: .leading, spacing: 2) {
                Text(title).fontWeight(.medium)
                Text(sub).font(.system(size: 12)).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }
        .padding(.vertical, 4)
    }

    private var ollama: some View {
        Form {
            Section {
                EngineRow(engine: content.engine, ready: content.ollama == .ready, install: actions.getOllama)
            } footer: {
                if content.engine.active {
                    Text("You can continue: it carries on in the background.")
                        .font(.caption).foregroundStyle(.secondary)
                } else if content.ollama != .ready {
                    Text("Already use Ollama? Open it, and Trace Engine uses yours instead.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
        }
        .formStyle(.grouped)
        .scrollDisabled(true)
    }

    private func status(_ text: String, done: Bool) -> some View {
        HStack(spacing: 8) {
            if done {
                Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
            } else {
                ProgressView().controlSize(.small)
            }
            Text(text)
        }
    }

    private var model: some View {
        Form {
            if let mac = content.mac, content.recommended == nil {
                Text("This Mac has \(mac.memoryGB) GB of memory, which is less than a good model needs.")
                    .foregroundStyle(.secondary)
            } else {
                Section {
                    chosenCard
                    downloadStatus
                }
            }
        }
        .formStyle(.grouped)
    }

    /// The one model setup will use: the pick for this Mac, or whatever was
    /// chosen under More options.
    @ViewBuilder private var chosenCard: some View {
        if let p = content.selected {
            HStack(spacing: 12) {
                Image(systemName: "cpu")
                    .font(.system(size: 18))
                    .foregroundStyle(Color.accentColor)
                    .frame(width: 38, height: 38)
                    .background(Color.accentColor.opacity(0.12), in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(p.title).font(.system(size: 14, weight: .semibold)).lineLimit(1)
                        if let badge = p.badge { tag(badge, .green) }
                    }
                    Text(p.detail).font(.system(size: 12)).foregroundStyle(.secondary).lineLimit(2)
                }
                Spacer(minLength: 8)
                Text(isInstalled(p) ? "Installed" : (p.approxGB > 0 ? "About \(size(p.approxGB))" : ""))
                    .font(.system(size: 12))
                    .foregroundStyle(.secondary)
            }
            .padding(.vertical, 4)
        } else if content.picksLoading {
            HStack { ProgressView().controlSize(.small); Text("Picking a model for this Mac…").foregroundStyle(.secondary) }
        } else {
            Text("Open More options to choose a model.").foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var downloadStatus: some View {
        switch content.download {
        case .running(let pct, let status):
            VStack(alignment: .leading, spacing: 4) {
                ProgressView(value: min(max(pct, 0), 100), total: 100)
                Text("\(Int(pct))% · \(status) · it keeps going if you continue").font(.caption).foregroundStyle(.secondary)
            }
        case .preparing:
            HStack { ProgressView().controlSize(.small); Text("Getting the model ready…").foregroundStyle(.secondary) }
        case .failed(let message):
            Label(message, systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                .fixedSize(horizontal: false, vertical: true)
        case .idle, .finished:
            if let q = content.queuedModel {
                Label("\(q) downloads as soon as the AI engine is ready. You don't need to wait here.",
                      systemImage: "clock")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    private func pickRow(_ p: ModelPick) -> some View {
        let chosen = content.selected == p
        return Button { actions.select(p) } label: {
            HStack(spacing: 10) {
                Image(systemName: chosen ? "largecircle.fill.circle" : "circle")
                    .foregroundStyle(chosen ? Color.accentColor : Color.secondary)
                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 6) {
                        Text(p.title).lineLimit(1)
                        if let badge = p.badge { tag(badge, .green) }
                        if isInstalled(p) { tag("Installed", .secondary) }
                    }
                    Text(p.detail).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
                Spacer(minLength: 0)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(isDownloading)
    }

    private var ready: some View {
        Form {
            if let model = content.downloadingModel, isDownloading {
                LabeledContent("Still downloading", value: model)
                    .help("It carries on in the background. The menu shows its progress.")
            }
            LabeledContent {
                TraceMark().stroke(Color.primary, style: StrokeStyle(lineWidth: 2.2, lineCap: .round))
                    .frame(width: 16, height: 16)
            } label: {
                Text("Find it in the menu bar")
            }
            if content.hasComputers {
                LabeledContent("Open an app you moved", value: "From the Dock or Spotlight, as usual")
                LabeledContent("Move more apps", value: "Settings › Apps")
                LabeledContent("Open another computer's files", value: "Settings › Computers")
            } else {
                LabeledContent("Connect a computer", value: "Settings › Computers")
                LabeledContent("Choose where apps run", value: "Settings › Apps")
            }
            LabeledContent("See which computer did what", value: "Settings › Activity")
        }
        .formStyle(.grouped)
        .scrollDisabled(true)
    }

    // MARK: Helpers

    private var isDownloading: Bool {
        switch content.download {
        case .running, .preparing: true
        default: false
        }
    }

    private func isInstalled(_ p: ModelPick) -> Bool {
        content.installed.contains { $0 == p.pullName || $0.hasPrefix(p.pullName + ":") }
    }

    private func useLink() {
        guard let name = ModelSearch.modelName(fromLink: link) else { return }
        actions.downloadLink(name)
        link = ""
    }

    private func tag(_ t: String, _ c: Color) -> some View {
        Text(t).font(.caption2.weight(.semibold)).foregroundStyle(c)
            .padding(.horizontal, 5).padding(.vertical, 1)
            .background(c.opacity(0.12), in: Capsule())
    }

    private func size(_ gb: Double) -> String {
        gb >= 10 ? "\(Int(gb.rounded())) GB" : String(format: "%.1f GB", gb)
    }

    private func friendly(_ status: String) -> String {
        if status.hasPrefix("pulling") && status != "pulling manifest" { return "Downloading" }
        if status.contains("verifying") { return "Checking the download" }
        if status.contains("writing") { return "Saving" }
        if status == "success" { return "Done" }
        return "Starting"
    }
}

/// Trace Engine's own copy of Ollama: offer it with its size, show it
/// installing, or say what went wrong. Used in setup and Settings.
public struct EngineRow: View {
    let engine: EngineState
    let ready: Bool
    let install: () -> Void

    public init(engine: EngineState, ready: Bool, install: @escaping () -> Void) {
        self.engine = engine
        self.ready = ready
        self.install = install
    }

    public var body: some View {
        if ready {
            Label("The AI engine is running", systemImage: "checkmark.circle.fill").foregroundStyle(.green)
        } else if engine.active {
            VStack(alignment: .leading, spacing: 4) {
                Text("Setting up the AI engine")
                ProgressView(value: min(max(engine.percent, 0), 100), total: 100)
                Text(engine.stage == "downloading" ? "\(Int(engine.percent))% · \(engine.stageText)" : engine.stageText)
                    .font(.caption).foregroundStyle(.secondary)
            }
        } else if engine.installed {
            HStack(spacing: 8) { ProgressView().controlSize(.small); Text("Starting the AI engine…") }
        } else {
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("AI engine")
                        Text("A one-time download of about \(engine.sizeText), straight from its publisher, checked before it's used.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Set Up · \(engine.sizeText)", action: install).buttonStyle(.borderedProminent)
                }
                if let err = engine.error, !err.isEmpty {
                    Text(err).font(.caption).foregroundStyle(.orange)
                }
            }
        }
    }
}
