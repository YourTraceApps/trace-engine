import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// Which Settings tab is showing. The menu opens Settings on a given tab.
enum SettingsTab: String, Hashable { case computers, apps, activity, models, connected, general }

/// The one place to change Trace Engine after setup: the computers first,
/// then what they do (activity, AI models), who may ask, and the rest.
struct SettingsView: View {
    @Bindable var state: AppState

    var body: some View {
        TabView(selection: $state.settingsTab) {
            ComputersTab(computers: state.computers, jobs: state.jobList, openModels: { state.settingsTab = .models })
                .tabItem { Label("Computers", systemImage: "desktopcomputer") }
                .tag(SettingsTab.computers)
            AppsTab(apps: state.everyApp)
                .tabItem { Label("Apps", systemImage: "square.grid.2x2") }
                .tag(SettingsTab.apps)
            ActivityTab(state: state)
                .tabItem { Label("Activity", systemImage: "waveform.path.ecg") }
                .tag(SettingsTab.activity)
            state.modelsWindow.embeddedView(engine: state.status == nil ? nil : AnyView(
                EngineRow(engine: state.engine, ready: state.status?.ollama.ok == true, install: { state.installEngine() })),
                tryIt: { state.tryWindow.show(state: state, openModels: { state.settingsTab = .models }) })
                .tabItem { Label("AI Models", systemImage: "cpu") }
                .tag(SettingsTab.models)
            ConnectedTab(state: state)
                .tabItem { Label("Connected", systemImage: "app.connected.to.app.below.fill") }
                .tag(SettingsTab.connected)
            GeneralTab(state: state)
                .tabItem { Label("General", systemImage: "gearshape") }
                .tag(SettingsTab.general)
        }
        .frame(width: 580, height: 620)
        // Again whenever the page is opened or a computer comes, goes or gets
        // a model, so what the others have is always there.
        .task(id: ModelsSeen(tab: state.settingsTab, computers: state.computers.pool?.members ?? [])) {
            await state.modelsWindow.reload()
        }
        .task(id: state.settingsTab) {
            guard state.settingsTab == .models else { return } // Computers keeps itself up to date
            while !Task.isCancelled {
                await state.computers.refresh()
                try? await Task.sleep(for: .seconds(2))
            }
        }
    }
}

private struct ModelsSeen: Equatable {
    let tab: SettingsTab
    let models: [String: [String]]

    init(tab: SettingsTab, computers: [PoolState.Member]) {
        self.tab = tab
        models = Dictionary(computers.map { ($0.id, $0.status.map { s in s.away ? [] : s.models + [s.why] } ?? []) },
                            uniquingKeysWith: { a, _ in a })
    }
}

private struct GeneralTab: View {
    @Bindable var state: AppState

    var body: some View {
        Form {
            Section {
                Toggle("Trace Engine is on", isOn: Binding(get: { !state.isStopped }, set: { state.setRunning($0) }))
                Toggle("Open at Login", isOn: Binding(get: { state.opensAtLogin }, set: { state.setOpensAtLogin($0) }))
                if let err = state.loginItemError {
                    Text(err).font(.caption).foregroundStyle(.orange)
                }
            } footer: {
                Text("Apps you connect can only use Trace Engine while it is on.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("About") {
                if let mac = state.mac {
                    LabeledContent("This Mac", value: "\(mac.chip) · \(mac.memoryGB) GB memory")
                }
                LabeledContent("Version", value: Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "–")
            }
            Section {
                Button("Run Setup Again…") { state.setup.show() }
            } footer: {
                Text("Walks through the first-run steps again. Nothing is removed.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
    }
}

private struct ConnectedTab: View {
    @Bindable var state: AppState
    @State private var open: ConnectedApp?
    @State private var adding = false

    var body: some View {
        Form {
            if !state.pending.isEmpty {
                Section("Waiting for approval") {
                    ForEach(state.pending) { p in
                        HStack {
                            VStack(alignment: .leading, spacing: 1) {
                                Text(p.appName)
                                Text("Code \(p.userCode)").font(.caption.monospaced()).foregroundStyle(.secondary)
                            }
                            Spacer()
                            Button("Deny") { state.decide(p, approve: false) }.controlSize(.small)
                            Button("Approve") { state.decide(p, approve: true) }.controlSize(.small).buttonStyle(.borderedProminent)
                        }
                    }
                }
            }
            Section {
                if state.connectedApps.isEmpty {
                    Text("No apps yet. An app asks to connect with its Connect Trace button, and you approve it.")
                        .foregroundStyle(.secondary)
                }
                ForEach(state.connectedApps) { app in
                    HStack(spacing: 10) {
                        AppIcon(name: app.appName).frame(width: 28, height: 28)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(app.appName)
                            Text("\(usedText(app.lastUsedAt)) · \(app.usage.requests) \(app.usage.requests == 1 ? "request" : "requests")")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                        Spacer()
                        if let url = Artwork.appURL(named: app.appName) {
                            Button("Open") { Artwork.openApp(url) }.controlSize(.small)
                                .accessibilityLabel("Open \(app.appName)")
                        }
                        Image(systemName: "chevron.right").font(.caption).foregroundStyle(.tertiary)
                    }
                    .contentShape(Rectangle())
                    .onTapGesture { open = app }
                    .help("See \(app.appName)'s use and settings")
                }
            } header: {
                Text("Connected")
            } footer: {
                Text("Click an app to see its use and choose what it may do online.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section {
                LabeledContent {
                    Button("Connect…") { adding = true }
                } label: {
                    Text("Connect another app")
                    Text("For an app that asks for an address and a key.")
                }
            }
        }
        .formStyle(.grouped)
        .sheet(isPresented: $adding) {
            NewAppView(add: { try await state.addApp(named: $0) }) { adding = false }
        }
        .sheet(item: $open) { app in AppDetailSheet(state: state, app: app) { open = nil } }
    }
}

/// Loads an app's use and online setting, and shows them.
private struct AppDetailSheet: View {
    let state: AppState
    let app: ConnectedApp
    let close: () -> Void
    @State private var days: [DayUsage] = []
    @State private var sent: [CloudSent] = []
    @State private var policy: OnlinePolicy = .usual
    @State private var jobs = false
    @State private var loaded = false

    private var isDevice: Bool { app.id.hasPrefix("phone:") }

    var body: some View {
        AppDetailView(app: app, days: days, sent: sent, isDevice: isDevice,
                      onlineSetUp: state.cloud?.connected == true,
                      policy: Binding(get: { policy }, set: { p in
                          policy = p
                          Task { try? await state.client.setAppOnlinePolicy(app.id, p) }
                      }),
                      jobs: Binding(get: { jobs }, set: { on in
                          jobs = on
                          Task {
                              do { try await state.client.setAppMayRunJobs(app.id, on) } catch { jobs = !on }
                          }
                      }),
                      remove: { state.remove(app); close() }, done: close)
            .task {
                guard !loaded else { return }
                loaded = true
                days = (try? await state.client.appUsage(app.id)) ?? []
                if !isDevice { policy = (try? await state.client.appOnlinePolicy(app.id)) ?? .usual }
                if !isDevice { jobs = (try? await state.client.appMayRunJobs(app.id)) ?? false }
                sent = ((try? await state.client.cloudLog()) ?? []).filter { $0.appName == app.appName }
            }
    }
}
