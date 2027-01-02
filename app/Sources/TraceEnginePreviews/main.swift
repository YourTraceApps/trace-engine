// Renders the menu and the approval window to PNG files with sample data:
//   swift run TraceEnginePreviews <output folder>
import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineShell
import TraceEngineUI

let out = URL(fileURLWithPath: CommandLine.arguments.dropFirst().first ?? "previews", isDirectory: true)
try FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)
let now = Date()

func app(_ name: String, minutesAgo: Double?) -> ConnectedApp {
    ConnectedApp(id: "g_" + name, appName: name, createdAt: now,
                 lastUsedAt: minutesAgo.map { now.addingTimeInterval(-$0 * 60) }, revoked: false,
                 usage: .init(requests: 0, promptTokens: 0, completionTokens: 0))
}

@MainActor func render(_ view: some View, _ name: String) {
    let r = ImageRenderer(content: view)
    r.scale = 2
    guard let img = r.nsImage, let tiff = img.tiffRepresentation,
          let png = NSBitmapImageRep(data: tiff)?.representation(using: .png, properties: [:]) else {
        print("could not render \(name)"); return
    }
    try? png.write(to: out.appendingPathComponent(name + ".png"))
    print("wrote \(name).png")
}

func room(_ tokens: Int, _ chosen: Int = 0) -> InstalledModel.Room {
    .init(tokens: chosen == 0 ? tokens : chosen, automatic: tokens, chosen: chosen,
          options: [16384, 32768, 65536, 131072].map { .init(tokens: $0, fits: $0 <= 65536) })
}
let installed = [InstalledModel(name: "gpt-oss:20b", sizeBytes: 12_900_000_000, isDefault: true, room: room(65536)),
                 InstalledModel(name: "qwen3.5:9b", sizeBytes: 6_600_000_000, isDefault: false, room: room(32768, 16384)),
                 InstalledModel(name: "llama3.2:3b", sizeBytes: 2_000_000_000, isDefault: false,
                                room: .init(tokens: 16384, automatic: 16384, chosen: 0, options: [])),
                 InstalledModel(name: "gemma4:e4b", sizeBytes: 9_600_000_000, isDefault: false)]
let on = MenuContent(engine: .on, models: installed, problem: nil,
                     apps: [app("Ledger", minutesAgo: 0.2), app("Example chat", minutesAgo: 9)], pendingCount: 0)
let empty = MenuContent(engine: .on, models: installed, problem: nil, apps: [], pendingCount: 0)
let down = MenuContent(engine: .on, models: [], problem: "The AI engine is not running. Turn Trace Engine off and on again, or choose Set Up in its settings, then try again.",
                       apps: [app("Ledger", minutesAgo: 43)], pendingCount: 1)
let off = MenuContent(engine: .stopped, models: installed, problem: nil, apps: [app("Ledger", minutesAgo: 3)], pendingCount: 0)

MainActor.assumeIsolated {
    @MainActor func menu(_ c: MenuContent, open: Bool = false) -> some View {
        MenuView(content: c, now: now, actions: .none, showModels: open)
            .background(Color(nsColor: .windowBackgroundColor))
    }
    render(menu(on), "menu-on")
    var gone = on; gone.moved = [.init(key: "a", name: "Firefox", computer: "Mac mini", icon: nil), .init(key: "b", name: "Obsidian", computer: "Home server", icon: nil)]
    render(menu(gone), "menu-moved")
    render(menu(on, open: true), "menu-models-open")
    render(menu(empty), "menu-empty")
    var fresh = down; fresh.usesAI = false; fresh.apps = []; fresh.pendingCount = 0
    render(menu(fresh), "menu-no-ai")
    render(menu(down), "menu-ollama-down")
    render(menu(off), "menu-off")
    render(menu(on).environment(\.colorScheme, .dark), "menu-dark")
    var withOnline = on
    withOnline.online = [.init(model: "cloud/claude-code/sonnet", title: "Claude plan", detail: "sonnet", inUse: true, asks: true),
                         .init(model: "cloud/codex/default", title: "ChatGPT plan", detail: "its usual model", inUse: false, asks: true)]
    render(menu(withOnline, open: true), "menu-online-in-use")
    var noOnline = empty
    noOnline.online = []
    render(menu(noOnline, open: true), "menu-add-online")
    let req = PendingRequest(userCode: "TULIP-42", appName: "Ledger", expiresAt: now.addingTimeInterval(300), replaces: false)
    render(ApprovalView(request: req) { _ in }.background(Color(nsColor: .windowBackgroundColor)), "approval")
    let again = PendingRequest(userCode: "MAPLE-17", appName: "Ledger", expiresAt: now.addingTimeInterval(300), replaces: true)
    render(ApprovalView(request: again) { _ in }, "approval-replaces")
    // An app with Connect Trace built in shows its logo, installed or not.
    let known = PendingRequest(userCode: "PINE-39", appName: "Row-Bot", expiresAt: now.addingTimeInterval(300), replaces: false)
    let approval = ApprovalView(request: known) { _ in }.background(Color(nsColor: .windowBackgroundColor))
    render(approval, "approval-known")
    render(approval.environment(\.colorScheme, .dark), "approval-known-dark")

    let q = CloudQuestion(id: "q1", appName: "Ledger", model: "big-model", messages: [
        .init(role: "system", text: "You are a careful assistant for a small accounting firm."),
        .init(role: "user", text: "Draft a reply to [PERSON_1] ([EMAIL_1]) at [ORG_1] explaining why their Q3 VAT return was late, and suggest paying from [IBAN_1]."),
    ], swaps: [
        .init(placeholder: "[PERSON_1]", kind: "PERSON", original: "Margaret Holt"),
        .init(placeholder: "[EMAIL_1]", kind: "EMAIL", original: "m.holt@holtandsons.example"),
        .init(placeholder: "[ORG_1]", kind: "ORG", original: "Holt & Sons Ltd"),
        .init(placeholder: "[IBAN_1]", kind: "IBAN", original: "GB82 WEST 1234 5698 7654 32"),
    ], namesChecked: true, expiresAt: now.addingTimeInterval(290))
    render(CloudSendView(question: q, scrolls: false) { _ in }.background(Color(nsColor: .windowBackgroundColor)), "cloud-send")
    let q2 = CloudQuestion(id: "q2", appName: "Example chat", model: "big-model", messages: [
        .init(role: "user", text: "Summarise this contract clause for me."),
    ], swaps: [], namesChecked: false, expiresAt: now.addingTimeInterval(290))
    @MainActor func online(_ svc: OnlineService?, key: String, checking: Bool = false, error: String? = nil) -> some View {
        OnlineSetupView(service: .constant(svc), key: .constant(key), otherAddress: .constant(""), checking: checking, error: error,
                        openKeyPage: { _ in }, cancel: {}, connect: {})
            .background(Color(nsColor: .windowBackgroundColor))
    }
    render(online(nil, key: ""), "online-setup-empty")
    render(online(.claudePlan, key: ""), "online-setup-claude-plan")
    render(online(.anthropic, key: "sk-ant-xxxxxxxx", checking: true), "online-setup-checking")
    render(online(.openai, key: "sk-bad", error: "That key didn't work. Check you copied all of it."), "online-setup-error")
    render(CloudSendView(question: q2, scrolls: false) { _ in }.background(Color(nsColor: .windowBackgroundColor)), "cloud-send-unchecked")

    let rec = ModelChoice(name: "gpt-oss:20b", tier: "Strong", sizeGB: 13, minMemoryGB: 32, note: "Best answers and tool use.")
    let mac = SystemInfo.Mac(chip: "Apple M4", memoryGB: 32)
    let picks = [
        ModelPick(title: "Qwen3-Coder-30B-A3B-Instruct", detail: "unsloth · 31B · about 18.3 GB · 464K downloads",
                  pullName: "hf.co/unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF", approxGB: 18.3, badge: "Most used"),
        ModelPick(title: "Qwen2.5-Coder-14B-Instruct", detail: "lmstudio-community · 15B · about 8.9 GB · 50K downloads",
                  pullName: "hf.co/lmstudio-community/Qwen2.5-Coder-14B-Instruct-GGUF", approxGB: 8.9, badge: nil),
        ModelPick(title: "DeepSeek-Coder-V2-Lite-Instruct", detail: "bartowski · 16B · about 9.4 GB · 70K downloads",
                  pullName: "hf.co/bartowski/DeepSeek-Coder-V2-Lite-Instruct-GGUF", approxGB: 9.4, badge: nil),
    ]
    let noop = SetupActions(next: {}, getOllama: {}, openOllama: {}, select: { _ in }, chooseUse: { _ in },
                            downloadLink: { _ in }, download: {}, cancelDownload: {}, finish: {})
    @MainActor func setup(_ step: SetupContent.Step, ollama: SetupContent.OllamaState = .ready, mac: SystemInfo.Mac? = mac,
                          download: SetupContent.Download = .idle, rec: ModelChoice? = rec) -> some View {
        SetupView(content: SetupContent(step: step, mac: mac, ollama: ollama, recommended: rec, useCase: .coding,
                                        picks: picks, installed: [], selected: picks[0], download: download), actions: noop)
            .background(Color(nsColor: .windowBackgroundColor))
    }
    render(setup(.model, download: .running(percent: 62, status: "pulling 3a9f")), "setup-3-downloading")
    render(directionsSheet(), "directions")

    // A Form is drawn by AppKit, so this one goes through a window that is
    // never shown.
    @MainActor func renderForm(_ view: some View, _ name: String, size: NSSize) {
        let host = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
        host.frame = NSRect(origin: .zero, size: size)
        let w = NSWindow(contentRect: host.frame, styleMask: [.borderless], backing: .buffered, defer: false)
        w.contentView = host
        RunLoop.main.run(until: Date().addingTimeInterval(0.5))
        host.layoutSubtreeIfNeeded()
        guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { return }
        host.cacheDisplay(in: host.bounds, to: rep)
        try? rep.representation(using: .png, properties: [:])?.write(to: out.appendingPathComponent(name + ".png"))
        print("wrote \(name).png")
    }
    var models = ModelsContent(installed: [installed[0], installed[2]], recommended: [rec], memoryGB: 32, job: .idle)
    models.whereRuns = [ModelWhere(name: "gpt-oss:20b", where: .here, wordsPerSecond: 19)]
    let actions = ModelsActions(makeDefault: { _ in }, remove: { _ in }, download: { _ in }, chooseFile: {}, cancel: {},
                                search: { _, _ in [] })
    models.bigger.supported = true
    models.bigger.setupMB = 269
    renderForm(ModelsView(content: models, actions: actions), "models-bigger-start", size: NSSize(width: 520, height: 760))
    models.bigger.ready = true
    models.bigger.models = [
        BiggerModel(name: "bigger/qwen4-35b-a3b", title: "Qwen4 35B-A3B", sizeBytes: 36_800_000_000, wordsPerSecond: 19, license: "apache-2.0", installed: true),
        BiggerModel(name: "bigger/mistral-5-nano-95b", title: "Mistral 5 Nano 95B", sizeBytes: 33_100_000_000, wordsPerSecond: 5,
                    license: "other", licenseUrl: "https://example.com"),
    ]
    models.bigger.inUse = "bigger/qwen4-35b-a3b"
    renderForm(ModelsView(content: models, actions: actions), "models-bigger", size: NSSize(width: 520, height: 820))

    models.bigger = BiggerModels()
    models.onlineEnabled = true
    models.online = [
        .init(account: "claude-code", provider: "claude-code", name: "Claude plan", models: ["sonnet", "opus"], inUse: "sonnet"),
        .init(account: "openai", provider: "openai", name: "OpenAI (work)", models: ["gpt-5.5"]),
        .init(account: "other", provider: "other", name: "Lab server", address: "https://lab.example/v1", models: ["big-model"]),
    ]
    renderForm(ModelsView(content: models, actions: actions), "models-online", size: NSSize(width: 580, height: 900))
    renderForm(OnlineEditView(online: models.online[1], offers: { _ in ["gpt-5.5", "gpt-5.5-mini", "gpt-5", "gpt-4.1", "o4"] },
                              save: { _, _ in nil }, done: {}), "online-edit", size: NSSize(width: 460, height: 560))
    let newApp = NewApp(appName: "DeepChat", address: "http://127.0.0.1:47631", key: "sk-local-example-key-shown-only-once")
    renderForm(NewAppView(add: { _ in newApp }, done: {}), "new-app", size: NSSize(width: 440, height: 170))
    renderForm(NewAppView(made: newApp, add: { _ in newApp }, done: {}), "new-app-key", size: NSSize(width: 440, height: 280))
    let samples = [app("Study Notes", minutesAgo: 1), app("Paper Search", minutesAgo: 0), app("Code Helper", minutesAgo: 4)]
    let answers = [AppActivity(app: "Study Notes", at: now, where: [.init(name: "Mac mini", done: 34), .init(name: "Studio PC", done: 12)]),
                   AppActivity(app: "Code Helper", at: now.addingTimeInterval(-240), where: [.init(name: "Studio PC", done: 58), .init(name: "Mac mini", done: 21), .init(name: "This computer", done: 6)])]
    let alone = PoolState(selfComputer: .init(id: "a", name: "MacBook Air", hardware: "32 GB of memory · Apple M4", memoryGB: 32, cores: 10, graphics: "Apple M4", gpuCores: 10, freeDiskGB: 312),
                          members: [], join: .init())
    let group = PoolState(selfComputer: alone.selfComputer, members: [
        .init(id: "b", name: "Mac mini", status: .init(away: false, busy: 0, memoryGB: 24, sharing: true, hardware: "24 GB of memory · Apple M4 Pro", cores: 12, graphics: "Apple M4 Pro", gpuCores: 16, freeDiskGB: 1640)),
        .init(id: "c", name: "Studio PC", status: .init(away: false, busy: 1, memoryGB: 32, sharing: true, cores: 16, graphics: "GeForce RTX 3060", graphicsGB: 12, freeDiskGB: 820)),
    ], join: .init(), jobs: true)
    let jobs = [Job(id: "1", app: "Paper Search", name: "1,200 papers", state: "running", pieces: 1200, done: 812, secondsLeft: 48,
                    computers: ["Mac mini", "Studio PC", "This Mac"],
                    places: [.init(id: "b", name: "Mac mini", running: 6, done: 318), .init(id: "c", name: "Studio PC", running: 8, done: 402),
                             .init(id: "", name: "MacBook Air", running: 4, done: 92)])]
    let near = Around(computers: [.init(id: "d", name: "Old MacBook Pro")], others: [.init(id: "192.0.2.4", name: "Kitchen iMac")])
    let finished = [Job(id: "2", app: "Study Notes", name: "Lecture scans", state: "done", pieces: 240, done: 240, computers: ["Mac mini", "Studio PC"],
                        places: [.init(id: "b", name: "Mac mini", running: 0, done: 96), .init(id: "c", name: "Studio PC", running: 0, done: 144)])]
    let today = Calendar.current.startOfDay(for: now)
    let week = [14, 22, 9, 31, 18, 6, 31].enumerated().map { i, n in
        ActivityHistory.Bar(at: Calendar.current.date(byAdding: .day, value: i - 6, to: today)!, answers: n, jobs: [0, 1, 0, 0, 1, 0, 2][i], uses: [2, 0, 3, 1, 4, 2, 5][i]) }
    let uses = [AppUse(id: 4, kind: .app, app: "Firefox", computer: "Home server", began: now.addingTimeInterval(-9000), ended: now.addingTimeInterval(-1500)),
                AppUse(id: 3, kind: .storage, app: "", computer: "Mac mini", began: now.addingTimeInterval(-9600)),
                AppUse(id: 2, kind: .added, app: "Firefox", computer: "Home server", began: now.addingTimeInterval(-9900)),
                AppUse(id: 1, kind: .app, app: "Blender", computer: "Mac mini", began: now.addingTimeInterval(-90000), ended: now.addingTimeInterval(-89970))]
    func looked(_ jobs: [Job]) -> ActivityHistory {
        .init(apps: ["Code Helper", "Paper Search", "Study Notes"], answers: answers, jobs: jobs, bars: week, total: 131, jobCount: jobs.count, uses: uses, useCount: uses.count)
    }
    let asked = [
        RecentRequest(id: 6, app: "Study Notes", at: now, model: "default", question: "Turn these lecture notes into ten practice questions, with short answers.", by: "Mac mini"),
        RecentRequest(id: 5, app: "Study Notes", at: now.addingTimeInterval(-300), model: "default", question: "Explain the second diagram in simpler words.", by: "Studio PC"),
        RecentRequest(id: 4, app: "Study Notes", at: now.addingTimeInterval(-840), model: "default", question: "What are the three main points of chapter 4?", by: "Mac mini")]
    renderForm(activityPreview(looked(finished), group, asked: asked, opened: "Study Notes"), "activity-open", size: NSSize(width: 580, height: 860))
    renderForm(activityPreview(looked(jobs + finished), group), "activity", size: NSSize(width: 580, height: 900))
    renderForm(activityPreview(.init(apps: [], answers: [], jobs: [], bars: [], total: 0, jobCount: 0), group, .today), "activity-empty", size: NSSize(width: 580, height: 420))
    let tried = Job(id: "3", name: "Try It", state: "done", pieces: 60, done: 60, computers: [], places: [
        .init(id: "b", name: "Mac mini", running: 0, done: 24), .init(id: "c", name: "Studio PC", running: 0, done: 27), .init(id: "", name: "This Mac", running: 0, done: 9)])
    renderForm(TryView(model: "llama3.2:3b", problem: nil, answer: .init(model: "llama3.2:3b", reply: "The capital of Portugal is Lisbon.", by: "Mac mini"),
                       ask: { _ in .init(model: "", reply: "") }, openModels: {}, job: tried, took: 2.4), "try", size: NSSize(width: 480, height: 470))
    var spread = models
    spread.bigger = BiggerModels()
    spread.online = Array(models.online.prefix(1).map { var o = $0; o.inUse = nil; return o })
    spread.elsewhere = [.init(id: "c", computer: "Studio PC", models: ["qwen3.8:27b"])]
    spread.elsewhereInUse = "qwen3.8:27b"
    spread.suitsThisMac = rec.name
    renderForm(ModelsView(content: spread, actions: actions), "models-spread", size: NSSize(width: 580, height: 900))
    // Product pictures: the real screens in a window, with example computers.
    @MainActor func product(_ view: some View, _ name: String, title: String, size: NSSize, dark: Bool) {
        let host = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
        let w = NSWindow(contentRect: NSRect(origin: .zero, size: size), styleMask: [.titled, .closable, .miniaturizable], backing: .buffered, defer: false)
        w.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        w.title = title
        w.contentView = host
        RunLoop.main.run(until: Date().addingTimeInterval(0.6))
        guard let frame = host.superview, let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(frame.bounds.width) * 2, pixelsHigh: Int(frame.bounds.height) * 2, bitsPerSample: 8, samplesPerPixel: 4,
                                                                      hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0) else { return }
        rep.size = frame.bounds.size  // twice the pixels, whatever screen it is drawn on
        frame.cacheDisplay(in: frame.bounds, to: rep)
        try? rep.representation(using: .png, properties: [:])?.write(to: out.appendingPathComponent(name + ".png"))
        print("wrote \(name).png")
    }
    let home = PoolState(selfComputer: alone.selfComputer, members: [
        .init(id: "b", name: "Mac mini", status: .init(away: false, busy: 0, memoryGB: 24, sharing: true, cores: 12, graphics: "Apple M4 Pro", gpuCores: 16, freeDiskGB: 1640)),
        .init(id: "c", name: "Studio PC", status: .init(away: false, busy: 0, memoryGB: 64, sharing: true, cores: 16, graphics: "GeForce RTX 4070", graphicsGB: 12, freeDiskGB: 820)),
        .init(id: "e", name: "Home server", status: .init(away: false, busy: 1, memoryGB: 128, sharing: true, cores: 32, graphics: "Radeon RX 7900 XTX", graphicsGB: 24, freeDiskGB: 7300)),
    ], join: .init(), jobs: true)
    let big = [Job(id: "9", app: "Study Notes", name: "Search 2,400 papers", state: "running", pieces: 2400, done: 1512, secondsLeft: 95, computers: [], places: [
        .init(id: "e", name: "Home server", running: 0, done: 702), .init(id: "b", name: "Mac mini", running: 6, done: 318),
        .init(id: "c", name: "Studio PC", running: 8, done: 428), .init(id: "", name: "MacBook Air", running: 4, done: 64)])]
    // One model too big for any of them, split the way pool.PlanCombine
    // splits it: by the memory each may use, 96, 48, 24 and 18 GB.
    var joined = home
    joined.split = .init(model: "qwen3:235b", busy: true, parts: [("e", 96.0), ("c", 48), ("", 24), ("b", 18)].map { .init(id: $0.0, gb: 142 * $0.1 / 186) })
    var fleet = spread
    fleet.online = []
    fleet.elsewhere = [.init(id: "e", computer: "Home server", models: ["gpt-oss:120b", "qwen3.8:27b"]),
                       .init(id: "c", computer: "Studio PC", models: ["gemma4:12b"]),
                       .init(id: "b", computer: "Mac mini", models: ["gpt-oss:20b"])]
    fleet.elsewhereInUse = "gpt-oss:120b"
    for dark in [false, true] {
        let end = dark ? "-dark" : ""
        product(computersPreview(home, near, jobs: big), "product-computers" + end, title: "Computers", size: NSSize(width: 580, height: 560), dark: dark)
        product(computersPreview(joined, near), "product-split" + end, title: "Computers", size: NSSize(width: 580, height: 490), dark: dark)
        product(computersPreview(home, near), "product-storage" + end, title: "Computers", size: NSSize(width: 580, height: 1000), dark: dark)
        product(activityPreview(looked(big + finished), home), "product-activity" + end, title: "Activity", size: NSSize(width: 580, height: 560), dark: dark)
        product(appsProductPreview(), "product-apps" + end, title: "Apps", size: NSSize(width: 580, height: 560), dark: dark)
        product(ModelsView(content: fleet, actions: actions), "product-models" + end, title: "AI Models", size: NSSize(width: 580, height: 560), dark: dark)
    }
    if ProcessInfo.processInfo.environment["TRACE_ENGINE_STATE"] != nil { renderForm(appsNow(), "apps-now", size: NSSize(width: 580, height: 1500)) }
    renderForm(serverPreview(step: "Installing it there…"), "server-adding", size: NSSize(width: 400, height: 240))
    renderForm(serverPreview(end: (false, "That server wants a password. Give it your key once in a terminal, then try again:\n  ssh-copy-id you@home-server")), "server-refused", size: NSSize(width: 400, height: 260))
    renderForm(findPreview("WhatsApp"), "apps-find", size: NSSize(width: 500, height: 440))
    renderForm(appsPreview(), "apps", size: NSSize(width: 580, height: 720))
    renderForm(computersPreview(alone, near), "computers-alone", size: NSSize(width: 580, height: 620))
    renderForm(computersPreview(group, near, jobs: jobs), "computers-group", size: NSSize(width: 580, height: 1100))
    renderForm(SetupView(content: SetupContent(step: .computers, mac: mac, ollama: .ready, recommended: rec, installed: [], selected: nil, download: .idle),
                         actions: SetupActions(next: {}, getOllama: {}, openOllama: {}, select: { _ in }, chooseUse: { _ in }, downloadLink: { _ in }, download: {}, cancelDownload: {}, finish: {}),
                         computersView: setupComputersPreview(alone, near)), "setup-2-computers", size: NSSize(width: 560, height: 580))
    var moving = SetupContent(step: .apps, mac: mac, ollama: .ready, recommended: rec, installed: [], selected: nil, download: .idle)
    moving.hasComputers = true
    renderForm(SetupView(content: moving, actions: SetupActions(next: {}, getOllama: {}, openOllama: {}, select: { _ in }, chooseUse: { _ in }, downloadLink: { _ in }, download: {}, cancelDownload: {}, finish: {}),
                         appsView: setupAppsPreview(group)), "setup-3-apps", size: NSSize(width: 560, height: 580))
    for (step, name) in [(SetupContent.Step.welcome, "setup-1-welcome"), (.ollama, "setup-3-engine"), (.model, "setup-4-model"), (.ready, "setup-5-ready")] {
        renderForm(setup(step, ollama: step == .ollama ? .notInstalled : .ready), name, size: NSSize(width: 560, height: 580))
    }
    let back = Color(nsColor: .windowBackgroundColor)
    render(ConnectRequestView(from: "MacBook Air", step: .match(code: "W3P-HKT"), answer: { _, _ in }, done: {}).background(back), "connect-asked")
    render(ConnectingView(name: "Mac mini", step: .match(code: "W3P-HKT"), approve: {}, again: {}, close: {}).background(back), "connect-match")
    render(ConnectingView(name: "Mac mini", step: .waiting(code: "W3P-HKT"), approve: {}, again: {}, close: {}).background(back), "connect-waiting")
    render(ConnectingView(name: "Mac mini", step: .connected, approve: {}, again: {}, close: {}).background(back), "connect-done")
    var together = on
    together.computers = Together(group)
    render(menu(together), "menu-computers")
}
