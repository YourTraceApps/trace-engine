import AppKit
import SwiftUI
import TraceEngineWindows

/// Where Trace Engine answers. The two settings are for trying it against one
/// other than this Mac's own.
func trialEngine() -> Engine? {
    let env = ProcessInfo.processInfo.environment, dir = env["TRACE_STATE"] ?? NSHomeDirectory() + "/Library/Application Support/TraceEngine"
    guard let secret = try? String(contentsOfFile: dir + "/admin.secret", encoding: .utf8) else { return nil }
    return Engine(port: env["TRACE_PORT"].flatMap { UInt16($0) } ?? 47631, secret: secret.trimmingCharacters(in: .whitespacesAndNewlines), host: env["TRACE_HOST"])
}

@MainActor @Observable
final class TrialModel {
    var status = ""
    var members: [Engine.Member] = []
    var chosen: Engine.Member?
    var apps: [RemoteApp] = []
    var search = ""
    @ObservationIgnored let engine = trialEngine()
    @ObservationIgnored private var listing: WindowLink?
    /// Each app has a connection of its own, so several can be open.
    @ObservationIgnored private var open: [String: AppSession] = [:]

    func start() async {
        guard let engine else { status = "Trace Engine isn’t running on this Mac."; return }
        do { members = try await engine.members() } catch { status = "Trace Engine isn’t answering on this Mac."; return }
        if chosen == nil { chosen = members.first }
        if members.isEmpty { status = "Connect another computer in Trace Engine first." }
    }
    func list() {
        guard let engine, let chosen else { return }
        apps = []; status = "Looking for apps on \(chosen.name)."; listing?.stop()
        let l = engine.link(to: chosen.id); listing = l
        l.onReady = { l.send(.listApps) }
        l.onMessage = { [weak self] m in Task { @MainActor in
            switch m {
            case .apps(let a): self?.apps = a; self?.status = "\(a.count) apps"; l.stop()
            case .problem(let p): self?.status = p
            default: break
            }
        } }
        l.onEnd = { [weak self] in let why = l.refusal; Task { @MainActor in if let why { self?.status = why } } }
        l.start()
    }
    func show(_ a: RemoteApp) {
        guard let engine, let chosen else { return }
        if let s = open[a.id] { s.show(); return }
        status = "Opening \(a.name)."
        let s = AppSession(engine: engine, computer: chosen.id, named: chosen.name, app: a)
        s.opened = { [weak self] in self?.status = "\(a.name) is running on \(chosen.name)." }
        s.ended = { [weak self] why in self?.open[a.id] = nil; self?.status = why ?? "" }
        open[a.id] = s
    }
}

struct TrialView: View {
    @State var m = TrialModel()
    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Picker("Apps on", selection: $m.chosen) { ForEach(m.members) { Text($0.name).tag(Optional($0)) } }.fixedSize()
                Spacer()
                TextField("Search", text: $m.search).frame(width: 180)
            }
            ScrollView { LazyVGrid(columns: [GridItem(.adaptive(minimum: 92))], spacing: 12) {
                ForEach(m.apps.filter { m.search.isEmpty || $0.name.localizedCaseInsensitiveContains(m.search) }) { a in
                    Button { m.show(a) } label: {
                        VStack(spacing: 4) {
                            if let d = a.icon, let i = NSImage(data: d) { Image(nsImage: i).resizable().frame(width: 48, height: 48) } else { Image(systemName: "app.dashed").font(.system(size: 38)).frame(width: 48, height: 48).foregroundStyle(.secondary) }
                            Text(a.name).font(.caption).lineLimit(2, reservesSpace: true).multilineTextAlignment(.center)
                        }.frame(width: 88).contentShape(.rect)
                    }.buttonStyle(.plain)
                }
            } }
            Text(m.status).foregroundStyle(.secondary)
        }
        .padding(20).frame(minWidth: 520, minHeight: 360)
        .task { await m.start() }.onChange(of: m.chosen) { m.list() }
    }
}

struct TrialApp: App {
    var body: some Scene { WindowGroup("Trace Window Trial") { TrialView() }.windowResizability(.contentMinSize) }
}
