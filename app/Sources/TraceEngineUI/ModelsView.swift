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
    /// The online services set up, in the person's order.
    public var online: [Online] = []
    /// Online models can be used at all; each question asks first.
    public var onlineEnabled = false
    public var onlineAsks = true
    /// Recent questions sent online, newest first.
    public var sent: [CloudSent] = []

    /// An online service set up here: a Claude or ChatGPT plan, or a
    /// service with a key, and its models that apps may ask for.
    public struct Online: Equatable, Identifiable {
        /// The service's id in Trace Engine ("claude-code", "openai-2").
        public var account: String
        public var provider: String
        /// "Claude plan", or what the person called it.
        public var name: String
        /// Its address, for a service the person typed in.
        public var address: String
        /// In the person's order.
        public var models: [String]
        /// The one of them apps get, if any.
        public var inUse: String?
        public init(account: String, provider: String, name: String, address: String = "", models: [String], inUse: String? = nil) {
            self.account = account; self.provider = provider; self.name = name; self.address = address
            self.models = models; self.inUse = inUse
        }
        public var id: String { account }
        public var isPlan: Bool { provider == "claude-code" || provider == "codex" }
        public var isOther: Bool { !OnlineService.all.contains { $0.id == provider } }
        /// What apps ask for: "cloud/claude-code/sonnet".
        public func model(_ m: String) -> String { "cloud/\(account)/\(m)" }
        /// "through Claude Code", or nothing for a service with a key.
        public var through: String? {
            OnlineService.all.first { $0.id == provider }?.tool.map { "Through \($0)" }
        }
        public static func title(_ m: String) -> String { m == "default" ? "Its usual model" : m }
    }
    /// Where each model would run and how fast it would answer.
    public var whereRuns: [ModelWhere] = []
    /// Models on the person's other computers that this Mac doesn't have.
    public var elsewhere: [Elsewhere] = []
    /// The model in use when it is on another computer.
    public var elsewhereInUse: String?

    public struct Elsewhere: Equatable, Identifiable {
        public var id: String
        public var computer: String
        public var models: [String]
        /// Why it can't answer now, for the person to read; "" when it can.
        public var waiting: String
        public init(id: String, computer: String, models: [String], waiting: String = "") {
            self.id = id; self.computer = computer; self.models = models; self.waiting = waiting
        }
    }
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
    /// Online: use it as the model in use, ask first or not,
    /// turn it off, disconnect, put the services in order, list what one
    /// offers, and save or set one up (both return an error to show).
    public var chooseOnline: (String) -> Void = { _ in }
    public var setOnlineAsks: (Bool) -> Void = { _ in }
    public var setOnlineEnabled: (Bool) -> Void = { _ in }
    public var removeOnline: (_ account: String) -> Void = { _ in }
    public var orderOnline: (_ accounts: [String]) -> Void = { _ in }
    public var onlineOffers: @MainActor (ModelsContent.Online) async -> [String] = { _ in [] }
    public var saveOnline: @MainActor (ModelsContent.Online, _ newKey: String?) async -> String? = { _, _ in nil }
    public var connectOnline: @MainActor (OnlineService, String) async -> String? = { _, _ in nil }
    /// Bigger models: find what suits this Mac, stop, get, remove and use one.
    public var checkBigger: () -> Void = {}
    public var cancelBigger: () -> Void = {}
    public var downloadBigger: (BiggerModel) -> Void = { _ in }
    public var removeBigger: (BiggerModel) -> Void = { _ in }
    public var useBigger: (BiggerModel) -> Void = { _ in }
    public var openKeyPage: (URL) -> Void = { _ in }
    /// Chooses how much a model can take in at once, in tokens; 0 is Automatic.
    public var setRoom: (InstalledModel, Int) -> Void = { _, _ in }
    /// Makes apps use a model on another computer.
    public var useElsewhere: (String) -> Void = { _ in }
    /// Opens Try It. Nil where there is no place for it, as in setup.
    public var tryIt: (() -> Void)?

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
    /// The online service being changed, or asked about removing.
    @State private var editing: ModelsContent.Online?
    @State private var onlineRemoving: ModelsContent.Online?
    /// A model that runs on your computers together, waiting to be confirmed.
    @State private var togetherAsk: TogetherAsk?
    /// A bigger model waiting for its speed, size and licence to be agreed.
    @State private var biggerAsk: BiggerModel?
    @State private var biggerRemoving: BiggerModel?
    /// More room than probably fits, waiting to be confirmed.
    @State private var roomAsk: RoomAsk?

    /// What sits at the top in Settings: the AI engine's own state.
    let engine: AnyView?

    public init(content: ModelsContent, actions: ModelsActions, engine: AnyView? = nil) {
        self.content = content
        self.actions = actions
        self.engine = engine
    }

    private var busy: Bool {
        if case .running = content.job { return true }
        return false
    }

    public var body: some View {
        Form {
            inUseCard
            jobSection
            if let engine { Section { engine } }
            if let tryIt = actions.tryIt {
                Section {
                    LabeledContent {
                        Button("Try It…", action: tryIt).controlSize(.small)
                    } label: {
                        Text("Try it")
                        Text("Ask the AI a question, or give your computers a quick job.").font(.caption).foregroundStyle(.secondary)
                    }
                }
            }

            if !content.installed.isEmpty {
                Section {
                    ForEach(content.installed) { m in localRow(m) }
                } header: {
                    Text("On this Mac")
                } footer: {
                    if content.installed.contains(where: { $0.room != nil }) {
                        Text("Room is how much a model can take in at once: long messages, files and an app's instructions. More room uses more memory. A thousand tokens is about 750 words.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            elsewhereSection
            if content.bigger.supported { biggerSection }
            onlineSection
            addSection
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
                            added: Set(content.online.filter(\.isPlan).map(\.provider)),
                            checking: checking, error: setupError, openKeyPage: actions.openKeyPage,
                            cancel: { settingUp = false }, connect: connect)
        }
        .sheet(item: $editing) { o in
            OnlineEditView(online: o, offers: actions.onlineOffers, save: actions.saveOnline, done: { editing = nil })
        }
        .confirmationDialog("Remove \(onlineRemoving?.name ?? "")?", isPresented: Binding(
            get: { onlineRemoving != nil }, set: { if !$0 { onlineRemoving = nil } }), presenting: onlineRemoving) { o in
            Button("Remove", role: .destructive) { actions.removeOnline(o.account) }
        } message: { o in
            Text(o.isPlan ? "Apps can't ask it any more. You can add it again." : "Its key is deleted from this Mac. You can add it again.")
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
        .alert("Use \(InstalledModel.Room.text(roomAsk?.tokens ?? 0))?", isPresented: Binding(
            get: { roomAsk != nil }, set: { if !$0 { roomAsk = nil } }), presenting: roomAsk) { ask in
            Button("Use It") { actions.setRoom(ask.model, ask.tokens) }
            Button("Cancel", role: .cancel) {}
        } message: { ask in
            Text("It probably won't fit in this Mac's memory with \(ask.model.name), so answers could be slow.")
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

    private var onlineInUse: ModelsContent.Online? { content.online.first { $0.inUse != nil } }

    /// The model apps get: the online one if picked, else the default here.
    private var inUseName: String {
        if let o = onlineInUse, let m = o.inUse { return o.model(m) }
        if !content.bigger.inUse.isEmpty { return content.bigger.inUse }
        if let e = content.elsewhereInUse { return e }
        return content.installed.first(where: \.isDefault)?.name ?? content.installed.first?.name ?? ""
    }

    /// What apps get, and the one place to change it.
    private var inUseCard: some View {
        Section {
            HStack(spacing: 12) {
                let online = onlineInUse
                Image(systemName: online == nil ? "cpu" : "globe")
                    .font(.system(size: 15))
                    .foregroundStyle(Color.accentColor)
                    .frame(width: 32, height: 32)
                    .background(Color.accentColor.opacity(0.12), in: Circle())
                VStack(alignment: .leading, spacing: 2) {
                    Text("Your apps use").font(.caption).foregroundStyle(.secondary)
                    Text(online.map { "\($0.name) · \(ModelsContent.Online.title($0.inUse ?? ""))" } ?? biggerInUse?.title ?? (inUseName.isEmpty ? "No model yet" : inUseName))
                        .font(.system(size: 15, weight: .semibold)).lineLimit(1)
                    Text(online == nil ? inUseNote
                         : "Online. Names and numbers are taken out first." + (content.onlineAsks ? " You approve each question." : ""))
                        .font(.caption).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Spacer()
                chooser
            }
            .padding(.vertical, 2)
        } footer: {
            Text("Each question goes to the best computer that's free. An app can also ask for a particular model.")
                .font(.caption).foregroundStyle(.secondary)
        }
    }

    /// Every model that could be in use, wherever it is.
    private var chooser: some View {
        Menu("Change") {
            if !content.installed.isEmpty {
                Section("On this Mac") {
                    ForEach(content.installed) { m in
                        Button(m.name) { confirmWhere(m.name) { actions.makeDefault(m) } }.disabled(m.name == inUseName)
                    }
                }
            }
            ForEach(content.elsewhere) { c in
                Section("On \(c.computer)") {
                    ForEach(c.models, id: \.self) { m in
                        Button(m) { confirmWhere(m) { actions.useElsewhere(m) } }.disabled(m == inUseName)
                    }
                }
            }
            let bigger = content.bigger.models.filter(\.installed)
            if !bigger.isEmpty {
                Section("Bigger models") {
                    ForEach(bigger) { m in Button(m.title) { actions.useBigger(m) }.disabled(m.name == inUseName) }
                }
            }
            ForEach(content.online) { o in
                Section("\(o.name) (online)") {
                    ForEach(o.models, id: \.self) { m in
                        Button(ModelsContent.Online.title(m)) { actions.chooseOnline(o.model(m)) }.disabled(o.inUse == m)
                    }
                }
            }
        }
        .fixedSize()
        .disabled(content.installed.isEmpty && content.elsewhere.isEmpty && content.online.isEmpty)
    }

    /// "In use", or a button that makes it so.
    @ViewBuilder private func use(_ inUse: Bool, _ name: String, _ go: @escaping () -> Void) -> some View {
        if inUse {
            tag("In use", .accentColor)
        } else {
            Button("Use", action: go).controlSize(.small).help("Make your apps use \(name)")
        }
    }

    /// Models the other computers have that this Mac doesn't.
    @ViewBuilder private var elsewhereSection: some View {
        if !content.elsewhere.isEmpty {
            Section {
                ForEach(content.elsewhere) { c in
                    ForEach(c.models, id: \.self) { m in
                        HStack(spacing: 8) {
                            VStack(alignment: .leading, spacing: 1) {
                                Text(m).lineLimit(1)
                                Text("On \(c.computer)").font(.caption).foregroundStyle(.secondary)
                                if !c.waiting.isEmpty {
                                    Text(c.waiting).font(.caption).foregroundStyle(.secondary)
                                        .fixedSize(horizontal: false, vertical: true)
                                }
                            }
                            Spacer()
                            use(m == inUseName, m) { confirmWhere(m) { actions.useElsewhere(m) } }
                        }
                    }
                }
            } header: {
                Text("On your other computers")
            } footer: {
                Text("Use them from this Mac as if they were here.").font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    /// A model on this Mac: click to use it.
    private func localRow(_ m: InstalledModel) -> some View {
        let inUse = m.name == inUseName
        return HStack(spacing: 8) {
            VStack(alignment: .leading, spacing: 1) {
                Text(m.name)
                if let note = content.recommended.first(where: { $0.name == m.name })?.note {
                    Text(note).font(.caption).foregroundStyle(.secondary)
                }
                whereLine(m.name)
                roomMenu(m)
            }
            Spacer()
            Text(m.sizeText).font(.caption).foregroundStyle(.secondary)
            use(inUse, m.name) { confirmWhere(m.name) { actions.makeDefault(m) } }
            Button(role: .destructive) { removing = m } label: { Image(systemName: "trash") }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Delete \(m.name) from this Mac")
        }
    }

    private struct RoomAsk {
        let model: InstalledModel
        let tokens: Int
    }

    /// "Room: Automatic (32,768 tokens)", and the choices.
    @ViewBuilder private func roomMenu(_ m: InstalledModel) -> some View {
        if let r = m.room, r.options.isEmpty {
            Text("Room: \(InstalledModel.Room.text(r.tokens)) while your computers share it")
                .font(.caption).foregroundStyle(.secondary)
        } else if let r = m.room {
            Menu {
                Picker("Room", selection: Binding(get: { r.chosen }, set: { n in
                    if r.options.contains(where: { $0.tokens == n && !$0.fits }) {
                        roomAsk = RoomAsk(model: m, tokens: n)
                    } else {
                        actions.setRoom(m, n)
                    }
                })) {
                    Text(r.automaticText).tag(0)
                    ForEach(r.options) { o in
                        Text(InstalledModel.Room.text(o.tokens) + (o.fits ? "" : " · may not fit")).tag(o.tokens)
                    }
                }
                .pickerStyle(.inline).labelsHidden()
            } label: {
                HStack(spacing: 3) {
                    Text("Room: " + (r.chosen == 0 ? r.automaticText : InstalledModel.Room.text(r.chosen)))
                    Image(systemName: "chevron.up.chevron.down").imageScale(.small)
                }
                .font(.caption)
            }
            .menuStyle(.button).buttonStyle(.plain).controlSize(.small).fixedSize()
            .foregroundStyle(.secondary)
            .help("How much \(m.name) can take in at once")
        }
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
                use(inUse, m.title) { actions.useBigger(m) }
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
    }

    /// Downloads that suit this Mac, then every other way to add one.
    private var addSection: some View {
        let notInstalled = content.recommended.filter { c in !content.installed.contains { $0.name == c.name } }
        return Section {
            ForEach(notInstalled) { c in
                let fits = content.memoryGB == 0 || content.memoryGB >= c.minMemoryGB
                HStack {
                    VStack(alignment: .leading, spacing: 1) {
                        HStack(spacing: 6) {
                            Text(c.name)
                            if c.name == content.suitsThisMac { tag("Suits this Mac", .green) }
                        }
                        Text("\(c.tier) · \(c.note)").font(.caption).foregroundStyle(.secondary)
                        if !fits { Text("Needs \(c.minMemoryGB) GB of memory. This Mac has \(content.memoryGB) GB.").font(.caption).foregroundStyle(.secondary) }
                        whereLine(c.name)
                    }
                    Spacer()
                    Button("Download \(sizeText(c.sizeGB))") { confirmWhere(c.name) { actions.download(c.name) } }
                        .controlSize(.small)
                        .disabled(busy || !fits)
                }
                .opacity(fits ? 1 : 0.5)
            }
            DisclosureGroup("Search, or add by name or file", isExpanded: $showAdvanced) {
                findRows
                searchRows
                addRows
            }
        } header: {
            Text("Add a model to this Mac")
        } footer: {
            if busy { Text("One download at a time. The others are ready when it finishes.").font(.caption).foregroundStyle(.secondary) }
            if showAdvanced {
                Text("Searching sends only your search words.").font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    /// The online services, each with its models under it. Always shown, so
    /// adding another is never hidden.
    @ViewBuilder private var onlineSection: some View {
        Section {
            ForEach(Array(content.online.enumerated()), id: \.element.id) { i, o in
                onlineRow(o, at: i)
                ForEach(o.models, id: \.self) { m in onlineModelRow(o, m) }
            }
            HStack {
                VStack(alignment: .leading, spacing: 1) {
                    Text(content.online.isEmpty ? "Use models online too" : "Add as many as you like")
                    Text("Your Claude or ChatGPT plan, OpenAI, Anthropic, Google, OpenRouter, or any service with an address and a key.")
                        .font(.caption).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Spacer()
                Button("Add a Service…") { service = nil; key = ""; otherAddress = ""; setupError = nil; settingUp = true }
                    .controlSize(.small)
            }
            if !content.online.isEmpty {
                Toggle("Ask me before each question", isOn: Binding(get: { content.onlineAsks }, set: actions.setOnlineAsks))
            }
        } header: {
            Text("Online")
        } footer: {
            if !content.online.isEmpty {
                Text("Names and numbers are taken out on this Mac before a question goes."
                     + (content.onlineAsks ? " Each one waits for your OK." : ""))
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    private func onlineRow(_ o: ModelsContent.Online, at i: Int) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "globe").foregroundStyle(.secondary).frame(width: 14)
            VStack(alignment: .leading, spacing: 1) {
                Text(o.name).fontWeight(.medium).lineLimit(1)
                if let sub = o.through ?? (o.isOther ? o.address : nil), !sub.isEmpty {
                    Text(sub).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
            }
            Spacer()
            if content.online.count > 1 {
                Button { move(i, by: -1) } label: { Image(systemName: "chevron.up") }
                    .disabled(i == 0).help("Move \(o.name) up")
                Button { move(i, by: 1) } label: { Image(systemName: "chevron.down") }
                    .disabled(i == content.online.count - 1).help("Move \(o.name) down")
            }
            Button("Edit…") { editing = o }.controlSize(.small).buttonStyle(.bordered)
            Button(role: .destructive) { onlineRemoving = o } label: { Image(systemName: "trash") }
                .foregroundStyle(.secondary).help("Remove \(o.name)")
        }
        .buttonStyle(.borderless)
    }

    private func onlineModelRow(_ o: ModelsContent.Online, _ m: String) -> some View {
        let using = o.inUse == m
        return HStack(spacing: 8) {
            Color.clear.frame(width: 14, height: 1)
            Text(ModelsContent.Online.title(m)).lineLimit(1)
            Spacer()
            use(using, "\(o.name) · \(ModelsContent.Online.title(m))") { actions.chooseOnline(o.model(m)) }
        }
    }

    private func move(_ i: Int, by d: Int) {
        var ids = content.online.map(\.account)
        guard ids.indices.contains(i + d) else { return }
        ids.swapAt(i, i + d)
        actions.orderOnline(ids)
    }

    private func connect() {
        guard let service else { return }
        checking = true
        setupError = nil
        Task { @MainActor in
            let error = await actions.connectOnline(service, key.trimmingCharacters(in: .whitespacesAndNewlines))
            checking = false
            if let error { setupError = error; return }
            settingUp = false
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
        if let c = content.elsewhere.first(where: { $0.models.contains(inUseName) }) { return "On \(c.computer)." }
        if content.elsewhereInUse == inUseName, !inUseName.isEmpty { return "On a computer that is away. It is woken when an app asks, or another model answers." }
        if inUseName.isEmpty { return "Download one below, or add an online service." }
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
