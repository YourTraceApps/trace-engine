import SwiftUI
import TraceEngineCore

/// Everything the Models window shows.
public struct ModelsContent {
    public enum Job: Equatable {
        case idle
        case running(title: String, percent: Double, status: String)
        case failed(String)
        case finished(String)
    }

    public var installed: [InstalledModel]
    public var recommended: [ModelChoice]
    public var memoryGB: Int
    public var job: Job
    /// The recommended model that suits this computer best.
    public var suitsThisMac: String?
    /// The online models set up, one per service.
    public var online: [Online] = []
    /// Online models can be used at all; each question asks first.
    public var onlineEnabled = false
    public var onlineAsks = true
    /// Recent questions sent online, newest first.
    public var sent: [CloudSent] = []

    /// An online model: a Claude or ChatGPT plan, or a service with a key.
    public struct Online: Equatable, Identifiable {
        /// The service's id in Trace Engine ("claude-code", "openai").
        public var account: String
        /// Its model in use, such as "sonnet".
        public var name: String
        /// "Claude plan, through Claude Code".
        public var service: String
        /// The service's models to choose from ("sonnet", "opus", …).
        public var choices: [String]
        public var inUse: Bool
        public init(account: String, name: String, service: String, choices: [String], inUse: Bool) {
            self.account = account; self.name = name; self.service = service; self.choices = choices; self.inUse = inUse
        }
        public var id: String { account }
        /// What apps ask for: "cloud/claude-code/sonnet".
        public var model: String { "cloud/\(account)/\(name)" }
    }
    /// Where each model would run and how fast it would answer.
    public var whereRuns: [ModelWhere] = []
    /// Models too big for this Mac's memory, which it runs with its storage's help.
    public var bigger = BiggerModels()

    public init(installed: [InstalledModel], recommended: [ModelChoice], memoryGB: Int, job: Job) {
        self.installed = installed
        self.recommended = recommended
        self.memoryGB = memoryGB
        self.job = job
    }
}

public struct ModelsActions {
    public var makeDefault: (InstalledModel) -> Void
    public var remove: (InstalledModel) -> Void
    public var download: (String) -> Void
    public var chooseFile: () -> Void
    public var cancel: () -> Void
    /// Searches Hugging Face: (words, include every publisher).
    public var search: @Sendable (String, Bool) async throws -> [FoundModel]
    /// Online: use it as the model in use, change its model, ask first or
    /// not, turn it off, disconnect, and set one up (returns an error to show).
    public var chooseOnline: (String) -> Void = { _ in }
    public var setOnlineModel: (_ account: String, _ model: String) -> Void = { _, _ in }
    public var setOnlineAsks: (Bool) -> Void = { _ in }
    public var setOnlineEnabled: (Bool) -> Void = { _ in }
    public var removeOnline: (_ account: String) -> Void = { _ in }
    public var connectOnline: @MainActor (OnlineService, String) async -> String? = { _, _ in nil }
    /// Bigger models: find what suits this Mac, stop, get, remove and use one.
    public var checkBigger: () -> Void = {}
    public var cancelBigger: () -> Void = {}
    public var downloadBigger: (BiggerModel) -> Void = { _ in }
    public var removeBigger: (BiggerModel) -> Void = { _ in }
    public var useBigger: (BiggerModel) -> Void = { _ in }
    public var openKeyPage: (URL) -> Void = { _ in }

    public init(makeDefault: @escaping (InstalledModel) -> Void, remove: @escaping (InstalledModel) -> Void,
                download: @escaping (String) -> Void, chooseFile: @escaping () -> Void, cancel: @escaping () -> Void,
                search: @escaping @Sendable (String, Bool) async throws -> [FoundModel]) {
        self.makeDefault = makeDefault
        self.remove = remove
        self.download = download
        self.chooseFile = chooseFile
        self.cancel = cancel
        self.search = search
    }
}

/// The Models window: what is installed, and three ways to add more.
public struct ModelsView: View {
    let content: ModelsContent
    let actions: ModelsActions
    @State private var name = ""
    @State private var useCase: UseCase = .chat
    @State private var query = ""
    @State private var everyone = false
    @State private var results: [FoundModel] = []
    @State private var searching = false
    @State private var searchError: String?
    @State private var showAdvanced = false
    @State private var removing: InstalledModel?
    // The set-up sheet for an online model.
    @State private var settingUp = false
    @State private var service: OnlineService?
    @State private var key = ""
    @State private var otherAddress = ""
    @State private var checking = false
    @State private var setupError: String?
    /// A model that runs on your computers together, waiting to be confirmed.
    @State private var togetherAsk: TogetherAsk?
    /// A bigger model waiting for its speed, size and licence to be agreed.
    @State private var biggerAsk: BiggerModel?
    @State private var biggerRemoving: BiggerModel?

    public init(content: ModelsContent, actions: ModelsActions) {
        self.content = content
        self.actions = actions
    }

    private var busy: Bool {
        if case .running = content.job { return true }
        return false
    }

    public var body: some View {
        Form {
            inUseCard

            if !content.installed.isEmpty {
                Section {
                    ForEach(content.installed) { m in localRow(m) }
                } header: {
                    Text("On this Mac")
                } footer: {
                    Text("Installed here. Questions stay on your own computers.").font(.caption).foregroundStyle(.secondary)
                }
            }

            if !content.online.isEmpty {
                Section {
                    ForEach(content.online) { o in onlineRow(o) }
                    Toggle("Ask me before each question", isOn: Binding(get: { content.onlineAsks }, set: actions.setOnlineAsks))
                } header: {
                    Text("Online")
                } footer: {
                    Text("Names and numbers are taken out on this Mac before a question goes."
                         + (content.onlineAsks ? " Each one waits for your OK." : ""))
                        .font(.caption).foregroundStyle(.secondary)
                }
            }

            addSection

            jobSection

            if content.bigger.supported { biggerSection }

            Section {
                Toggle("Show advanced ways to add models", isOn: $showAdvanced.animation(.easeOut(duration: 0.15)))
            }
            if showAdvanced {
                Section("Find a model") { findRows }
                Section {
                    searchRows
                } header: {
                    Text("Search all models")
                } footer: {
                    Text("Searching sends only your search words. Your prompts never leave this Mac.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Section("Add by name or file") { addRows }
            }
        }
        .formStyle(.grouped)
        .frame(minWidth: 480, minHeight: 300)
        .confirmationDialog("Delete \(removing?.name ?? "")?", isPresented: Binding(
            get: { removing != nil }, set: { if !$0 { removing = nil } })) {
            Button("Delete \(removing?.sizeText ?? "")", role: .destructive) {
                if let m = removing { actions.remove(m) }
                removing = nil
            }
        } message: {
            Text("It's removed from this Mac. You can download it again later.")
        }
        .sheet(isPresented: $settingUp) {
            OnlineSetupView(service: $service, key: $key, otherAddress: $otherAddress,
                            checking: checking, error: setupError, openKeyPage: actions.openKeyPage,
                            cancel: { settingUp = false }, connect: connect)
        }
        .alert("Download \(biggerAsk?.title ?? "")?", isPresented: Binding(
            get: { biggerAsk != nil }, set: { if !$0 { biggerAsk = nil } }), presenting: biggerAsk) { m in
            Button("Download \(m.sizeText)") { actions.downloadBigger(m) }
            if let page = m.licensePage { Button("Read the Licence") { actions.openKeyPage(page) } }
            Button("Cancel", role: .cancel) {}
        } message: { m in
            Text("Answers come at \(m.speedText). It takes \(m.sizeText) of storage on this Mac."
                 + (m.licensePage == nil ? "" : " Check its licence before commercial use."))
        }
        .confirmationDialog("Delete \(biggerRemoving?.title ?? "")?", isPresented: Binding(
            get: { biggerRemoving != nil }, set: { if !$0 { biggerRemoving = nil } }), presenting: biggerRemoving) { m in
            Button("Delete \(m.sizeText)", role: .destructive) { actions.removeBigger(m) }
        } message: { _ in
            Text("It's removed from this Mac. You can download it again later.")
        }
        .alert("Runs on your computers together", isPresented: Binding(
            get: { togetherAsk != nil }, set: { if !$0 { togetherAsk = nil } }), presenting: togetherAsk) { ask in
            Button("Use It") { ask.go() }
            Button("Cancel", role: .cancel) {}
        } message: { ask in
            Text("Answers come at about \(ask.words) \(ask.words == 1 ? "word" : "words") a second. Your computers share the work while their owners' settings allow it.")
        }
    }

    // MARK: Where it runs

    private struct TogetherAsk {
        let words: Int
        let go: () -> Void
    }

    /// Runs go, after asking first when the model runs on your computers
    /// together.
    private func confirmWhere(_ name: String, _ go: @escaping () -> Void) {
        if let w = content.whereRuns.first(where: { $0.name == name }), w.where == .together {
            togetherAsk = TogetherAsk(words: max(1, w.wordsPerSecond), go: go)
        } else {
            go()
        }
    }

    /// "Runs on this Mac · about 9 words a second", under a model's name.
    @ViewBuilder private func whereLine(_ name: String) -> some View {
        if let w = content.whereRuns.first(where: { $0.name == name }), let runs = w.runsText {
            HStack(spacing: 5) {
                Text(runs)
                if w.where == .together && w.beta { tag("Beta", .secondary) }
                if let speed = w.speedText { Text("· \(speed)") }
            }
            .font(.caption).foregroundStyle(.secondary)
        }
    }

    /// The model apps get: the online one if picked, else the default here.
    private var inUseName: String {
        if let o = content.online.first(where: \.inUse) { return o.model }
        if !content.bigger.inUse.isEmpty { return content.bigger.inUse }
        return content.installed.first(where: \.isDefault)?.name ?? content.installed.first?.name ?? ""
    }

    /// What apps get, said once, at the top.
    @ViewBuilder private var inUseCard: some View {
        Section {
            HStack(spacing: 12) {
                let online = content.online.first { $0.model == inUseName }
                Image(systemName: online == nil ? "cpu" : "globe")
                    .font(.system(size: 15))
                    .foregroundStyle(Color.accentColor)
                    .frame(width: 32, height: 32)
                    .background(Color.accentColor.opacity(0.12), in: Circle())
                VStack(alignment: .leading, spacing: 2) {
                    Text("Apps use \(online.map { "\($0.service) · \($0.name)" } ?? biggerInUse?.title ?? inUseName)")
                        .font(.system(size: 13, weight: .semibold))
                    Text(online == nil ? inUseNote
                         : "Online. Names and numbers are taken out first." + (content.onlineAsks ? " You approve each question." : ""))
                        .font(.caption).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(.vertical, 2)
        } footer: {
            Text("Choose another below. Apps can still ask for a particular one.")
                .font(.caption).foregroundStyle(.secondary)
        }
    }

    /// A model on this Mac: click to use it.
    private func localRow(_ m: InstalledModel) -> some View {
        let inUse = m.name == inUseName
        return HStack(spacing: 8) {
            Image(systemName: "checkmark")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Color.accentColor)
                .opacity(inUse ? 1 : 0)
                .frame(width: 14)
            VStack(alignment: .leading, spacing: 1) {
                Text(m.name)
                if let note = content.recommended.first(where: { $0.name == m.name })?.note {
                    Text(note).font(.caption).foregroundStyle(.secondary)
                }
                whereLine(m.name)
            }
            Spacer()
            Text(m.sizeText).font(.caption).foregroundStyle(.secondary)
            Button(role: .destructive) { removing = m } label: { Image(systemName: "trash") }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Delete \(m.name) from this Mac")
        }
        .contentShape(Rectangle())
        .onTapGesture { if !inUse { confirmWhere(m.name) { actions.makeDefault(m) } } }
        .help(inUse ? "Apps use this model" : "Click to make apps use \(m.name)")
    }

    private var biggerInUse: BiggerModel? { content.bigger.models.first { $0.name == inUseName } }

    /// Nothing here is downloaded before a button is pressed.
    @ViewBuilder private var biggerSection: some View {
        let b = content.bigger
        Section {
            if let stage = b.stage, !stage.isEmpty {
                progressRow("Checking this Mac", b.percent,
                            stage == "downloading" ? "\(Int(b.percent))%" : "Finding the models that suit it. This takes a few minutes.")
            }
            ForEach(b.models) { m in
                if m.name == b.downloading {
                    progressRow(m.title, b.downloadPercent, "\(Int(b.downloadPercent))% of \(m.sizeText)")
                } else {
                    biggerRow(m)
                }
            }
            if (b.stage ?? "").isEmpty {
                if !b.ready {
                    HStack {
                        Image(systemName: "sparkle.magnifyingglass").foregroundStyle(.secondary).frame(width: 14)
                        VStack(alignment: .leading, spacing: 1) {
                            Text("See what this Mac can run")
                            Text("Models larger than its memory, using its storage too. Downloads about \(b.setupMB) MB first.")
                                .font(.caption).foregroundStyle(.secondary)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        Spacer()
                        Button("Check This Mac", action: actions.checkBigger).controlSize(.small)
                    }
                } else if b.models.isEmpty {
                    Text("The models above are the best match for this Mac.").foregroundStyle(.secondary)
                }
            }
            if let error = b.error, !error.isEmpty {
                Label(error, systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }
        } header: {
            Text("Bigger models")
        }
    }

    private func progressRow(_ title: String, _ percent: Double, _ note: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(title)
                Spacer()
                Button("Cancel", action: actions.cancelBigger).controlSize(.small)
            }
            ProgressView(value: min(max(percent, 0), 100), total: 100)
            Text(note).font(.caption).foregroundStyle(.secondary)
        }
    }

    private func biggerRow(_ m: BiggerModel) -> some View {
        let inUse = m.name == inUseName
        return HStack(spacing: 8) {
            Image(systemName: m.installed ? "checkmark" : "arrow.down.circle")
                .font(.system(size: m.installed ? 11 : 13, weight: m.installed ? .semibold : .regular))
                .foregroundStyle(m.installed ? Color.accentColor : .secondary)
                .opacity(m.installed && !inUse ? 0 : 1)
                .frame(width: 14)
            VStack(alignment: .leading, spacing: 1) {
                Text(m.title)
                Text("Runs on this Mac · \(m.speedText)").font(.caption).foregroundStyle(.secondary)
                if m.licensePage != nil {
                    Text("Check the licence before commercial use.").font(.caption).foregroundStyle(.secondary)
                }
            }
            Spacer()
            if m.installed {
                Text(m.sizeText).font(.caption).foregroundStyle(.secondary)
                Button(role: .destructive) { biggerRemoving = m } label: { Image(systemName: "trash") }
                    .buttonStyle(.borderless)
                    .foregroundStyle(.secondary)
                    .help("Delete \(m.title) from this Mac")
            } else {
                Button("Download \(m.sizeText)") { biggerAsk = m }
                    .controlSize(.small)
                    .disabled(content.bigger.busy)
            }
        }
        .contentShape(Rectangle())
        .onTapGesture { if m.installed && !inUse { actions.useBigger(m) } }
        .help(!m.installed ? "" : inUse ? "Apps use this model" : "Click to make apps use \(m.title)")
    }

    /// Downloads that suit this Mac, and online services.
    @ViewBuilder private var addSection: some View {
        let notInstalled = content.recommended.filter { c in !content.installed.contains { $0.name == c.name } }
        Section("Add a model") {
            ForEach(notInstalled) { c in
                let fits = content.memoryGB == 0 || content.memoryGB >= c.minMemoryGB
                HStack {
                    Image(systemName: "arrow.down.circle").foregroundStyle(.secondary).frame(width: 14)
                    VStack(alignment: .leading, spacing: 1) {
                        Text("\(c.name)")
                        Text("\(c.tier) · \(c.note)").font(.caption).foregroundStyle(.secondary)
                        whereLine(c.name)
                    }
                    Spacer()
                    Button("Download \(sizeText(c.sizeGB))") { confirmWhere(c.name) { actions.download(c.name) } }
                        .controlSize(.small)
                        .disabled(busy || !fits)
                }
                .opacity(fits ? 1 : 0.5)
            }
            HStack {
                Image(systemName: "globe").foregroundStyle(.secondary).frame(width: 14)
                VStack(alignment: .leading, spacing: 1) {
                    Text("Online")
                    Text("Your Claude or ChatGPT plan, or a service with a key.").font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Button(content.online.isEmpty ? "Add…" : "Add Another…") {
                    service = nil; key = ""; setupError = nil; settingUp = true
                }
                .controlSize(.small)
            }
        }
    }

    private func onlineRow(_ o: ModelsContent.Online) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "checkmark")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Color.accentColor)
                .opacity(o.model == inUseName ? 1 : 0)
                .frame(width: 14)
            Image(systemName: "globe").foregroundStyle(.secondary)
            Text(o.service).lineLimit(1)
            Spacer()
            if o.choices.count > 1 {
                Picker("", selection: Binding(get: { o.name }, set: { actions.setOnlineModel(o.account, $0) })) {
                    ForEach(o.choices, id: \.self) { Text($0).tag($0) }
                }
                .labelsHidden()
                .fixedSize()
            } else {
                Text(o.name).foregroundStyle(.secondary)
            }
            Button(role: .destructive) { actions.removeOnline(o.account) } label: { Image(systemName: "trash") }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Remove \(o.service)")
        }
        .contentShape(Rectangle())
        .onTapGesture { if o.model != inUseName { actions.chooseOnline(o.model) } }
        .help(o.model == inUseName ? "Apps use this model" : "Click to make apps use \(o.service) · \(o.name)")
    }

    private func connect() {
        guard let service else { return }
        checking = true
        setupError = nil
        Task { @MainActor in
            let error = await actions.connectOnline(service, key.trimmingCharacters(in: .whitespacesAndNewlines))
            checking = false
            if let error { setupError = error } else { settingUp = false }
        }
    }

    /// Adding a model by name or link, or from a file.
    @ViewBuilder private var addRows: some View {
        HStack {
            TextField("", text: $name, prompt: Text("A Hugging Face or Ollama link, or a model name"))
                .labelsHidden()
                .textFieldStyle(.roundedBorder)
                .onSubmit(download)
            Button("Download", action: download)
                .disabled(ModelSearch.modelName(fromLink: name) == nil || busy)
        }
        HStack {
            Text("A model file on this Mac")
            Spacer()
            Button("Choose File…", action: actions.chooseFile).disabled(busy)
        }
    }

    /// "Strong · qwen3.8:27b" for recommended models, the name otherwise.
    private func label(for name: String) -> String {
        guard let c = content.recommended.first(where: { $0.name == name }) else { return name }
        return name == content.suitsThisMac ? "\(c.tier) · \(name) (suits this Mac)" : "\(c.tier) · \(name)"
    }

    private var inUseNote: String {
        let note = content.recommended.first(where: { $0.name == inUseName })?.note
        return note.map { "On this Mac. \($0)" } ?? "On this Mac."
    }

    @ViewBuilder private var jobSection: some View {
        switch content.job {
        case .idle:
            EmptyView()
        case .running(let title, let pct, let status):
            Section {
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text(title).font(.headline)
                        Spacer()
                        Button("Cancel", action: actions.cancel).controlSize(.small)
                    }
                    ProgressView(value: min(max(pct, 0), 100), total: 100)
                    Text("\(Int(pct))% · \(status)").font(.caption).foregroundStyle(.secondary)
                }
            }
        case .failed(let message):
            Section {
                Label(message, systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }
        case .finished(let message):
            Section {
                Label(message, systemImage: "checkmark.circle.fill").foregroundStyle(.green)
            }
        }
    }

    private func download() {
        guard let n = ModelSearch.modelName(fromLink: name), !busy else { return }
        actions.download(n)
        name = ""
    }

    // MARK: Find a model

    @ViewBuilder private var findRows: some View {
        Picker("For", selection: $useCase) {
            ForEach(UseCase.allCases) { Text($0.rawValue).tag($0) }
        }
        .pickerStyle(.menu)
        .onChange(of: useCase) { query = ""; runSearch() }
        let picks = useCase.picks.compactMap { n in content.recommended.first { $0.name == n } }
        ForEach(picks) { c in pickRow(c) }
    }

    /// One of Trace's picks for the chosen use.
    private func pickRow(_ c: ModelChoice) -> some View {
        let installed = content.installed.contains { $0.name == c.name }
        let fits = content.memoryGB == 0 || content.memoryGB >= c.minMemoryGB
        return HStack {
            VStack(alignment: .leading, spacing: 1) {
                Text(c.name)
                Text("\(fits ? "Fits this Mac" : "Needs \(c.minMemoryGB) GB of memory") · about \(sizeText(c.sizeGB)) · \(c.note)")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
            downloadButton(installed: installed, enabled: fits) { actions.download(c.name) }
        }
        .opacity(fits ? 1 : 0.55)
    }

    /// Search across all models, fitting ones first.
    @ViewBuilder private var searchRows: some View {
        HStack {
            TextField("", text: $query, prompt: Text("Search all models"))
                .labelsHidden()
                .textFieldStyle(.roundedBorder)
                .onSubmit(runSearch)
            Button("Search", action: runSearch).disabled(searching)
        }
        Toggle("Show models from all publishers", isOn: $everyone)
            .onChange(of: everyone) { runSearch() }
        if searching {
            HStack { ProgressView().controlSize(.small); Text("Searching…").foregroundStyle(.secondary) }
        } else if let searchError {
            Text(searchError).foregroundStyle(.secondary)
        } else {
            let shown = results.filter(useCase.suits)
            let ordered = shown.filter { $0.fits(memoryGB: content.memoryGB) } + shown.filter { !$0.fits(memoryGB: content.memoryGB) }
            ForEach(ordered.prefix(6)) { m in resultRow(m) }
        }
        Color.clear.frame(height: 0)
            .task(id: showAdvanced) { if showAdvanced && results.isEmpty { runSearch() } }
    }

    private func downloadButton(installed: Bool, enabled: Bool, _ go: @escaping () -> Void) -> some View {
        Group {
            if installed {
                Text("On this Mac").font(.caption).foregroundStyle(.secondary)
            } else {
                Button("Download", action: go).controlSize(.small).disabled(busy || !enabled)
            }
        }
        .frame(width: 96, alignment: .trailing)
    }

    private func resultRow(_ m: FoundModel) -> some View {
        let fits = m.fits(memoryGB: content.memoryGB)
        let installed = content.installed.contains { $0.name.hasPrefix(m.pullName) }
        return HStack {
            VStack(alignment: .leading, spacing: 1) {
                Text(m.plainTitle).lineLimit(1)
                Text(detail(m)).font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
            downloadButton(installed: installed, enabled: fits) { actions.download(m.pullName) }
        }
        .opacity(fits ? 1 : 0.55)
    }

    private func detail(_ m: FoundModel) -> String {
        var parts: [String] = []
        if m.paramsB > 0 {
            parts.append(m.fits(memoryGB: content.memoryGB) ? "Fits this Mac" : "Too big for this Mac")
            parts.append("about \(sizeText(m.approxGB))")
        }
        if !m.trusted { parts.append("from \(m.publisher)") }
        return parts.joined(separator: " · ")
    }

    private func tag(_ t: String, _ c: Color) -> some View {
        Text(t).font(.caption2.weight(.semibold)).foregroundStyle(c)
            .padding(.horizontal, 5).padding(.vertical, 1)
            .background(c.opacity(0.12), in: Capsule())
    }

    private func runSearch() {
        let text = query.trimmingCharacters(in: .whitespaces).isEmpty ? useCaseQuery : query
        let all = everyone
        searching = true
        searchError = nil
        Task {
            do {
                results = try await actions.search(text, all)
            } catch {
                searchError = "Can't search right now. Check the connection, or paste a link below."
            }
            searching = false
        }
    }

    private var useCaseQuery: String {
        switch useCase {
        case .chat: "instruct"
        case .coding: "coder"
        case .reasoning: "thinking"
        case .vision: "vl"
        }
    }

    private func sizeText(_ gb: Double) -> String {
        gb >= 10 ? "\(Int(gb.rounded())) GB" : String(format: "%.1f GB", gb)
    }
}
