import SwiftUI
import TraceEngineCore

/// What the menu shows. Built by the app from the gateway's answers, or by
/// the preview tool from sample data.
public struct MenuContent {
    public enum Engine: Equatable { case on, starting, stopped, off(String) }

    public var engine: Engine
    /// Installed chat models, the default one marked.
    public var models: [InstalledModel]
    /// What is wrong with Ollama or the models, if anything.
    public var problem: String?
    public var apps: [ConnectedApp]
    public var pendingCount: Int

    /// A model download in progress.
    public struct Download: Equatable {
        public let model: String
        public let percent: Double
        public let status: String
        public init(model: String, percent: Double, status: String) {
            self.model = model
            self.percent = percent
            self.status = status
        }
    }
    public var download: Download?
    /// This person has had a model here before, so one missing is a problem
    /// to show. Until then AI models are only an offer.
    public var usesAI = true
    public var opensAtLogin = false
    /// While working with other computers: which one answered last
    /// ("Last answer: …"), and the note when another model stands in.
    public var lastAnswer: String?
    /// The apps the person runs on another computer.
    public var moved: [Moved] = []
    public struct Moved: Equatable {
        public let key: String, name: String, computer: String, icon: Data?
        public init(key: String, name: String, computer: String, icon: Data?) { self.key = key; self.name = name; self.computer = computer; self.icon = icon }
    }
    /// What this computer and the others add up to.
    public var computers: Together?
    public var fallbackNote: String?
    /// While working with other computers: whether sharing is paused, which
    /// turns the menu's pause row into "Resume Sharing". Nil on its own.
    public var sharingPaused: Bool?

    /// The online model set up in Settings › Online, if any.
    public struct Online: Equatable {
        /// What apps ask for, such as "cloud/sonnet".
        public let model: String
        /// "Claude plan".
        public let title: String
        /// "sonnet".
        public let detail: String
        public let inUse: Bool
        /// Each question waits for approval.
        public let asks: Bool
        public init(model: String, title: String, detail: String, inUse: Bool, asks: Bool) {
            self.model = model
            self.title = title
            self.detail = detail
            self.inUse = inUse
            self.asks = asks
        }
    }
    public var online: [Online] = []

    public init(engine: Engine, models: [InstalledModel], problem: String?, apps: [ConnectedApp], pendingCount: Int) {
        self.engine = engine
        self.models = models
        self.problem = problem
        self.apps = apps
        self.pendingCount = pendingCount
    }

    var defaultModel: InstalledModel? { models.first(where: \.isDefault) ?? models.first }
    var onlineInUse: Bool { online.contains(where: \.inUse) }
}

/// What the menu can ask the app to do.
public struct MenuActions {
    public var setRunning: (Bool) -> Void
    public var chooseModel: (InstalledModel) -> Void
    public var getModels: () -> Void
    public var chooseOnline: (String) -> Void = { _ in }
    public var setUpOnline: () -> Void = {}
    public var cancelDownload: () -> Void = {}
    public var setOpensAtLogin: (Bool) -> Void = { _ in }
    public var pauseSharing: () -> Void = {}
    public var resumeSharing: () -> Void = {}
    public var checkForUpdates: (() -> Void)?
    public var remove: (ConnectedApp) -> Void
    public var showComputers: () -> Void = {}
    public var showJobs: () -> Void = {}
    public var showApps: () -> Void = {}
    public var openMoved: (String) -> Void = { _ in }
    public var setup: () -> Void
    public var quit: () -> Void

    public init(setRunning: @escaping (Bool) -> Void, chooseModel: @escaping (InstalledModel) -> Void,
                getModels: @escaping () -> Void, remove: @escaping (ConnectedApp) -> Void,
                setup: @escaping () -> Void, quit: @escaping () -> Void) {
        self.setRunning = setRunning
        self.chooseModel = chooseModel
        self.getModels = getModels
        self.remove = remove
        self.setup = setup
        self.quit = quit
    }

    @MainActor public static var none: MenuActions { MenuActions(setRunning: { _ in }, chooseModel: { _ in }, getModels: {},
                                         remove: { _ in }, setup: {}, quit: {}) }
}

/// The window under the menu-bar icon, laid out like the system's own menus
/// (Wi-Fi, Bluetooth): a switch at the top, sections with quiet headers,
/// rows that highlight under the pointer.
public struct MenuView: View {
    let content: MenuContent
    let now: Date
    let actions: MenuActions
    @State private var showModels: Bool

    public init(content: MenuContent, now: Date = Date(), actions: MenuActions, showModels: Bool = false) {
        self.content = content
        self.now = now
        self.actions = actions
        _showModels = State(initialValue: showModels)
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            header
            separator
            sectionHeader("Your Computers")
            iconRow("desktopcomputer", content.computers?.title ?? "This Mac", content.computers?.detail ?? "Starting…", actions.showComputers)
            iconRow("square.grid.2x2", "Apps", "Choose which computer runs each one", actions.showApps)
            ForEach(content.moved.prefix(5), id: \.key) { m in
                MenuRow(action: { actions.openMoved(m.key) }) {
                    Group {
                        if let i = m.icon.flatMap(NSImage.init(data:)) { Image(nsImage: i).resizable() } else { Image(systemName: "app.dashed").foregroundStyle(.secondary) }
                    }.frame(width: 18, height: 18).padding(.leading, 36)
                    Text(m.name).lineLimit(1)
                    Spacer()
                    Text(m.computer).font(.system(size: 11)).foregroundStyle(.secondary).lineLimit(1)
                }.help("Open \(m.name) from \(m.computer)")
            }
            iconRow("waveform.path.ecg", "Activity", "Which computer did what", actions.showJobs)
            if let paused = content.sharingPaused {
                MenuRow(action: paused ? actions.resumeSharing : actions.pauseSharing) {
                    Text(paused ? "Resume Sharing" : "Pause Sharing for an Hour")
                }
            }
            separator
            sectionHeader(content.pendingCount > 0 ? "Connected Apps · \(content.pendingCount) waiting" : "Connected Apps")
            appsSection
            separator
            sectionHeader("AI Models")
            if let d = content.download { downloadRow(d) }
            modelSection
            poolLines
            separator
            if let check = actions.checkForUpdates {
                MenuRow(action: check) { Text("Check for Updates…") }
            }
            MenuRow(action: actions.setup) {
                Text("Settings…")
                Spacer()
                Text("⌘,").foregroundStyle(.tertiary)
            }
            .keyboardShortcut(",")
            MenuRow(action: actions.quit) {
                Text("Quit Trace Engine")
                Spacer()
                Text("⌘Q").foregroundStyle(.tertiary)
            }
            .keyboardShortcut("q")
        }
        .font(.system(size: 13))
        .padding(.vertical, 6)
        .frame(width: 300)
    }

    // MARK: Parts

    private var isRunning: Bool {
        switch content.engine {
        case .on, .starting: true
        default: false
        }
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack {
                Text(Bundle.main.bundleIdentifier?.hasSuffix(".preview") == true ? Brand.name + " Preview" : Brand.name).font(.system(size: 13, weight: .semibold))
                Spacer()
                Toggle("", isOn: Binding(get: { isRunning }, set: { actions.setRunning($0) }))
                    .toggleStyle(.switch)
                    .labelsHidden()
                    .controlSize(.small)
            }
            Text(statusLine)
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.horizontal, 14)
        .padding(.top, 6)
        .padding(.bottom, 8)
    }

    private var statusLine: String {
        switch content.engine {
        case .on: "On · ready for your apps"
        case .starting: "Starting…"
        case .stopped: "Off · connected apps can't use it until you turn it on"
        case .off(let why): why
        }
    }

    private var separator: some View {
        Divider().padding(.horizontal, 10).padding(.vertical, 5)
    }

    private func sectionHeader(_ t: String) -> some View {
        Text(t)
            .font(.system(size: 11, weight: .semibold))
            .foregroundStyle(.secondary)
            .padding(.horizontal, 14)
            .padding(.bottom, 3)
    }

    private func iconRow(_ symbol: String, _ title: String, _ detail: String, _ action: @escaping () -> Void) -> some View {
        MenuRow(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 12))
                .foregroundStyle(Color.accentColor)
                .frame(width: 26, height: 26)
                .background(Color.accentColor.opacity(0.15), in: Circle())
            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                Text(detail).font(.system(size: 11)).foregroundStyle(.secondary)
            }
            Spacer()
        }
    }

    @ViewBuilder private var modelSection: some View {
        if !content.usesAI, content.models.isEmpty, content.online.isEmpty, content.download == nil {
            MenuRow(action: actions.getModels) {
                Text("Set Up AI Models…")
                Spacer()
                Text("Optional").font(.system(size: 11)).foregroundStyle(.secondary)
            }
        } else if let problem = content.problem {
            MenuRow(action: actions.getModels) {
                Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    .frame(width: 26, height: 26)
                VStack(alignment: .leading, spacing: 1) {
                    Text(content.models.isEmpty ? "No model ready" : "The AI engine isn't ready")
                    Text(problem).font(.system(size: 11)).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        } else if let current = content.defaultModel {
            MenuRow(action: { withAnimation(.easeOut(duration: 0.15)) { showModels.toggle() } }) {
                Image(systemName: content.onlineInUse ? "globe" : "cpu")
                    .font(.system(size: 12.5))
                    .foregroundStyle(Color.accentColor)
                    .frame(width: 26, height: 26)
                    .background(Color.accentColor.opacity(0.15), in: Circle())
                VStack(alignment: .leading, spacing: 1) {
                    if let o = content.online.first(where: \.inUse) {
                        Text("\(o.title) · \(o.detail)")
                        Text(o.asks ? "Online · asks you before each question" : "Online · names and numbers taken out")
                            .font(.system(size: 11)).foregroundStyle(.secondary)
                    } else {
                        Text(current.name)
                        Text(modelDetail(current)).font(.system(size: 11)).foregroundStyle(.secondary)
                    }
                }
                Spacer()
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(.tertiary)
                    .rotationEffect(.degrees(showModels ? 90 : 0))
            }
            if showModels {
                ForEach(content.models) { m in
                    MenuRow(action: { actions.chooseModel(m) }) {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .semibold))
                            .opacity(m.isDefault && !content.onlineInUse ? 1 : 0)
                            .frame(width: 26)
                        Text(m.name)
                        Spacer()
                        Text(m.sizeText).font(.system(size: 11)).foregroundStyle(.secondary)
                    }
                }
                ForEach(content.online, id: \.model) { o in
                    MenuRow(action: { actions.chooseOnline(o.model) }) {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .semibold))
                            .opacity(o.inUse ? 1 : 0)
                            .frame(width: 26)
                        Text("\(o.title) · \(o.detail)")
                        Spacer()
                        Label("Online", systemImage: "globe").labelStyle(.titleAndIcon)
                            .font(.system(size: 11)).foregroundStyle(.secondary)
                    }
                }
                MenuRow(action: actions.getModels) {
                    Color.clear.frame(width: 26, height: 1)
                    Text("Manage Models…").foregroundStyle(.secondary)
                }
                if content.online.isEmpty {
                    MenuRow(action: actions.setUpOnline) {
                        Color.clear.frame(width: 26, height: 1)
                        Text("Add an Online Model…").foregroundStyle(.secondary)
                    }
                }
            }
        }
    }

    @ViewBuilder private var poolLines: some View {
        let lines = [content.lastAnswer, content.fallbackNote].compactMap { $0 }
        if !lines.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                ForEach(lines, id: \.self) { line in
                    Text(line)
                        .font(.system(size: 11))
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 4)
        }
    }

    private func downloadRow(_ d: MenuContent.Download) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text("Downloading \(d.model)").lineLimit(1)
                Spacer()
                Button("Cancel", action: actions.cancelDownload)
                    .buttonStyle(.borderless)
                    .font(.system(size: 11.5))
            }
            ProgressView(value: min(max(d.percent, 0), 100), total: 100)
            Text("\(Int(d.percent))% · \(d.status)").font(.system(size: 11)).foregroundStyle(.secondary)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 4)
    }

    private func modelDetail(_ m: InstalledModel) -> String {
        let others = content.models.count - 1
        let more = others > 0 ? " · \(others) more installed" : ""
        return isRunning ? "Ready · \(m.sizeText)\(more)" : "Off\(more)"
    }

    @ViewBuilder private var appsSection: some View {
        if content.apps.isEmpty {
            Text("None yet. Apps ask with a Connect Trace button, and you approve them.")
                .font(.system(size: 11.5))
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 14)
                .padding(.vertical, 4)
        } else {
            ForEach(content.apps) { app in
                AppRow(app: app, now: now) { actions.remove(app) }
            }
        }
    }
}

/// A row that highlights under the pointer, like a menu item.
struct MenuRow<Content: View>: View {
    let action: () -> Void
    @ViewBuilder var content: Content
    @State private var hovering = false

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) { content }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(hovering ? Color.primary.opacity(0.08) : .clear,
                            in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.horizontal, 6)
        .onHover { hovering = $0 }
    }
}

/// One connected app: its real icon when it can be found, its name, when it
/// was last used, and a remove button that appears under the pointer.
struct AppRow: View {
    let app: ConnectedApp
    let now: Date
    let remove: () -> Void
    @State private var hovering = false

    var body: some View {
        HStack(spacing: 10) {
            icon.frame(width: 26, height: 26)
            VStack(alignment: .leading, spacing: 1) {
                Text(app.appName).lineLimit(1)
                Text(usedText(app.lastUsedAt, now: now)).font(.system(size: 11)).foregroundStyle(.secondary)
            }
            Spacer(minLength: 8)
            if let url = Artwork.appURL(named: app.appName) {
                Button("Open") { Artwork.openApp(url) }.controlSize(.small)
                    .accessibilityLabel("Open \(app.appName)")
            }
            Button(action: remove) {
                Image(systemName: "xmark.circle.fill")
                    .font(.system(size: 14))
                    .foregroundStyle(hovering ? Color.secondary : Color(nsColor: .tertiaryLabelColor))
            }
            .buttonStyle(.plain)
            .help("Remove \(app.appName). It can ask to connect again.")
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(hovering ? Color.primary.opacity(0.08) : .clear, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
        .padding(.horizontal, 6)
        .onHover { hovering = $0 }
    }

    @ViewBuilder private var icon: some View {
        if let img = Artwork.appIcon(named: app.appName) {
            Image(nsImage: img).resizable().interpolation(.high)
        } else {
            Text(String(app.appName.prefix(1)).uppercased())
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(.secondary)
                .frame(width: 26, height: 26)
                .background(Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
    }
}
