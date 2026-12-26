// Renders the menu and the approval window to PNG files with sample data:
//   swift run TraceEnginePreviews <output folder>
import AppKit
import SwiftUI
import TraceEngineCore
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

let installed = [InstalledModel(name: "gpt-oss:20b", sizeBytes: 12_900_000_000, isDefault: true),
                 InstalledModel(name: "qwen3.5:9b", sizeBytes: 6_600_000_000, isDefault: false),
                 InstalledModel(name: "llama3.2:3b", sizeBytes: 2_000_000_000, isDefault: false),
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
    render(menu(on, open: true), "menu-models-open")
    render(menu(empty), "menu-empty")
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
    render(setup(.welcome), "setup-1-welcome")
    render(setup(.ollama, ollama: .notInstalled), "setup-2-ollama")
    render(setup(.model), "setup-3-model")
    render(setup(.model, download: .running(percent: 62, status: "pulling 3a9f")), "setup-3-downloading")
    render(setup(.ready), "setup-4-ready")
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
    var models = ModelsContent(installed: Array(installed.prefix(2)), recommended: [rec], memoryGB: 32, job: .idle)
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
}
