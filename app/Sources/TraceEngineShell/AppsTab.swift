import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI
import TraceEngineWindows

/// Settings › Apps: every app on the person's computers, and where each runs.
struct AppsTab: View {
    @Bindable var apps: AppsController
    /// In setup only what can move shows, with this under it.
    var setup: AnyView?
    @State private var search = ""
    /// "" for every computer, "here", or a computer's ID.
    @State private var on = ""

    private var shown: [EveryApp] {
        apps.apps.filter { a in
            (search.isEmpty || a.name.localizedCaseInsensitiveContains(search))
                && (on.isEmpty || a.places.contains { $0.id == (on == "here" ? "" : on) })
        }
    }
    private var away: [EveryApp] { shown.filter { !apps.place($0).id.isEmpty && $0.here != nil } }
    private var elsewhere: [EveryApp] { shown.filter { $0.here == nil } }
    private var here: [EveryApp] { shown.filter { a in a.here != nil && !away.contains { $0.id == a.id } } }
    private var movable: [EveryApp] { here.filter { !apps.targets($0).isEmpty } }
    private var staying: [EveryApp] { here.filter { apps.targets($0).isEmpty } }
    @State private var showStaying = false
    /// What the person is finding a version of, or adding.
    @State private var picking: EveryApp?
    @State private var finding: Finding?
    /// The app whose logins the person is about to bring.
    @State private var bring: EveryApp?
    /// The browser that is about to get this Mac's links.
    @State private var links: EveryApp?

    var body: some View {
        Form {
            if setup == nil { Section {
                HStack {
                    TextField("Search", text: $search, prompt: Text("Search your apps")).labelsHidden()
                    Picker("Show", selection: $on) {
                        Text("All Computers").tag("")
                        Text("This Mac").tag("here")
                        ForEach(apps.computers) { Text($0.name).tag($0.id) }
                    }.labelsHidden().fixedSize()
                    if !apps.canAdd.isEmpty { Button("Add App…") { finding = Finding(app: nil) } }
                }
                if let p = apps.problem { Text(p).foregroundStyle(.orange) }
                ForEach(apps.missing, id: \.name) { m in
                    LabeledContent(m.name) { Text(m.why).foregroundStyle(.secondary) }
                }
            } footer: {
                Text("Choose where each app runs. One that runs on another computer opens in a window here and uses that computer's memory and processor.")
                    .font(.caption).foregroundStyle(.secondary)
            } } else if let p = apps.problem { Section { Text(p).foregroundStyle(.orange) } }
            if !away.isEmpty {
                Section { ForEach(away) { row($0) } } header: { Text("Moved off this Mac") } footer: {
                    Text("Open these as you always do, from the Dock or Spotlight. If the other computer is off, they open here.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if !movable.isEmpty {
                Section { ForEach(movable) { row($0) } } header: { Text("Can move") } footer: {
                    Text("An app starts fresh on the other computer, so sign in to it there once. The one here stays until you delete it.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            } else if setup != nil, away.isEmpty {
                Section { Text(apps.looking ? "Looking for apps that can move…" : "None of this Mac’s apps can move to that computer yet.").foregroundStyle(.secondary) }
            }
            if let setup { setup } else {
            if !elsewhere.isEmpty { Section("On your other computers") { ForEach(elsewhere) { row($0) } } }
            sharing
            if !staying.isEmpty {
                Section {
                    DisclosureGroup("\(staying.count) more \(staying.count == 1 ? "app" : "apps") on this Mac", isExpanded: Binding(get: { showStaying || !search.isEmpty }, set: { showStaying = $0 })) {
                        ForEach(staying) { row($0) }
                    }
                } footer: {
                    Text(apps.computers.isEmpty ? "Connect another computer to move apps to it." : apps.canAdd.isEmpty ? "To use one on another Mac, install it there first." : "Trace Engine found no match for these by name. Choose Find… to look for one yourself.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if shown.isEmpty { Section { Text(apps.looking ? "Looking for your apps…" : "No apps found.").foregroundStyle(.secondary) } }
            }
        }
        .formStyle(.grouped)
        .sheet(item: $picking) { PickShortcut(apps: apps, app: $0) }
        .sheet(item: $finding) { FindApp(apps: apps, app: $0.app, typed: $0.app?.name ?? "") }
        .alert("Bring your \(bring?.name ?? "") logins to \(bring.map { apps.place($0).computer } ?? "")?", isPresented: Binding(get: { bring != nil }, set: { if !$0 { bring = nil } }), presenting: bring) { a in
            Button("Bring Logins") { apps.bringLogins(a) }
            Button("Cancel", role: .cancel) {}
        } message: { a in
            Text("They go straight there over the encrypted connection between your computers. Anyone who can use your account on \(apps.place(a).computer) can then use them too. The ones on this Mac stay as they are.")
        }
        .alert("Open links in \(links?.name ?? "")?", isPresented: Binding(get: { links != nil }, set: { if !$0 { links = nil } }), presenting: links) { a in
            Button("Continue") { apps.setOpensLinks(a, true) }
            Button("Cancel", role: .cancel) {}
        } message: { a in
            Text("macOS will ask about \(Self.ownName), which passes each link on to \(a.name) on \(apps.place(a).computer). Choose Use “\(Self.ownName)”.")
        }
        .task {
            await apps.look()
            while !Task.isCancelled { try? await Task.sleep(for: .seconds(2)); apps.weigh() }
        }
    }

    private func row(_ a: EveryApp) -> some View {
        let place = apps.place(a)
        return HStack(spacing: 10) {
            Group {
                if let d = a.icon, let i = NSImage(data: d) { Image(nsImage: i).resizable() } else { AppIcon(name: a.name) }
            }.frame(width: 28, height: 28)
            VStack(alignment: .leading, spacing: 1) {
                Text(a.name).lineLimit(1)
                if let line = line(a, place) { Text(line).font(.caption).foregroundStyle(.secondary) }
            }
            Spacer()
            if apps.adding[a.id] != nil {
                ProgressView().controlSize(.small)
            } else if choices(a, place).count > 1 {
                Picker("Where \(a.name) runs", selection: Binding(get: { place.id }, set: { apps.pick(a, $0) })) {
                    ForEach(choices(a, place), id: \.id) { Text($0.name).tag($0.id) }
                }.labelsHidden().fixedSize()
            } else if a.here != nil, place.id.isEmpty, !apps.canAdd.isEmpty {
                Button("Find…") { finding = Finding(app: a) }.controlSize(.small).accessibilityLabel("Find \(a.name) for another computer")
            } else {
                Text(place.computer).foregroundStyle(.secondary)
            }
            if apps.openHereStill(a), apps.running[a.id] == nil {
                Button("Move Now") { apps.moveNow(a) }.controlSize(.small).buttonStyle(.borderedProminent)
                    .help("Opens \(a.name) on \(place.computer) and quits it here")
            }
            Button("Open") { apps.open(a) }.controlSize(.small).accessibilityLabel("Open \(a.name)")
            if !place.id.isEmpty {
                Menu { more(a, place) } label: { Image(systemName: "ellipsis") }
                    .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize().foregroundStyle(.secondary)
                    .accessibilityLabel("More for \(a.name)")
            }
        }
        .contextMenu { more(a, place) }
    }

    /// What else there is to do with an app, behind its ⋯ and a right click.
    @ViewBuilder private func more(_ a: EveryApp, _ place: EveryApp.Place) -> some View {
        Group {
            if apps.canBring(a) {
                Button(apps.brought.contains(a.id) ? "Bring Your Logins Again…" : "Bring Your Logins…") { bring = a }.disabled(apps.bringing != nil)
            }
            if a.web, apps.rules[a.id] != nil || apps.opensLinks(a) {
                Toggle("Open This Mac’s Links in \(a.name)", isOn: Binding(get: { apps.opensLinks(a) }, set: { if $0 { links = a } else { apps.setOpensLinks(a, false) } }))
            }
            if apps.canUseAnywhere(a.id) {
                Toggle("Use It in Any App with \(apps.shortcut(a.id))", isOn: Binding(get: { apps.usedAnywhere(a.id) }, set: { apps.useAnywhere(a.id, $0) }))
                Button("Change Its Shortcut…") { picking = a }.disabled(!apps.usedAnywhere(a.id))
                Toggle("Let It Hear This Mac’s Microphone", isOn: Binding(get: { apps.hears(a.id) }, set: { apps.setHears(a.id, $0) }))
            }
            if apps.canBring(a) || a.web || apps.canUseAnywhere(a.id) { Divider() }
            if a.here != nil, !apps.canAdd.isEmpty { Button("Choose Another Version…") { finding = Finding(app: a) } }
            if a.here == nil, apps.rules[a.id] != nil { Button("Take Off This List") { apps.forget(a) } }
            if !place.id.isEmpty {
                if let here = a.here { Button("Open on This Mac This Time") { apps.openHere(here.app) } }
                if apps.hasIcon(a) { Button("Remove Its Icon from Applications") { apps.removeIcon(a) } } else { Button("Add an Icon to Applications") { apps.addIcon(a) } }
            }
        }
    }

    /// Every computer the app can run on, wherever it runs now.
    private func choices(_ a: EveryApp, _ place: EveryApp.Place) -> [(id: String, name: String)] {
        var out = a.places.map { (id: $0.id, name: $0.computer) }
        for t in apps.targets(a) where !out.contains(where: { $0.id == t.id }) { out.append((t.id, t.computer)) }
        if !out.contains(where: { $0.id == place.id }) { out.append((place.id, "\(place.computer) (away)")) }
        return out
    }

    private static let ownName = Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "Trace Engine"

    private func line(_ a: EveryApp, _ place: EveryApp.Place) -> String? {
        if let c = apps.adding[a.id] { return "Being added to \(c). This can take a few minutes." }
        if let came = apps.running[a.id], !(came && apps.usedAnywhere(a.id)) { return came ? "Running on \(place.computer)" : "Opening on \(place.computer)…" }
        if apps.running[a.id] == true, apps.usedAnywhere(a.id) { return "Running on \(place.computer). Press \(apps.shortcut(a.id)) in any app" }
        if apps.openHereStill(a) { return "Still open on this Mac" }
        if apps.bringing == a.id { return "Bringing your logins…" }
        if apps.runsOnWeb(a) { return "Its web version, in its own window" }
        if apps.canBring(a), !apps.brought.contains(a.id) { return "Your logins can come too, from ⋯" }
        if a.here?.app == "com.google.Chrome", apps.computers.first(where: { $0.id == place.id })?.system.hasPrefix("linux/") == true {
            return "Sign in there once and turn on sync to get your passwords"
        }
        guard place.id.isEmpty, let id = a.here?.app else { return nil }
        let m = apps.memory[id] ?? 0, d = apps.sizes[id] ?? 0
        let parts = [m > 50_000_000 ? "Using \(m.formatted(.byteCount(style: .memory))) of memory" : nil, d > 50_000_000 ? "\(d.formatted(.byteCount(style: .file))) on disk" : nil].compactMap { $0 }
        let how = AppCatalog.calls.contains(id) && !apps.targets(a).isEmpty ? "For messages. Make calls on this Mac" : nil
        let all = parts + [how].compactMap { $0 }
        return all.isEmpty ? nil : all.joined(separator: " · ")
    }

    private var sharing: some View {
        Section {
            Toggle(isOn: Binding(get: { apps.shares }, set: { apps.setShares($0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Let my other computers use this Mac's apps")
                    Text(apps.lent > 0 ? "In use by another of your computers now." : "They can open any app here and use it as you would. For computers you own.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if apps.shares {
                if !apps.canSee { allow("Screen Recording, to show an app's window") { apps.allowSeeing() } }
                if !apps.canControl { allow("Accessibility, to pass on clicks and typing") { apps.allowControl() } }
            }
        } header: { Text("Sharing") }
    }
    private func allow(_ what: String, _ ask: @escaping () -> Void) -> some View {
        LabeledContent("macOS needs you to allow \(what)") { Button("Allow…", action: ask).controlSize(.small) }
    }
}

struct Finding: Identifiable { let app: EveryApp?; var id: String { app?.id ?? "" } }

/// Everything another computer can add: its whole app store, and any website
/// in a window of its own.
struct FindApp: View {
    let apps: AppsController
    /// The app on this Mac it stands in for, or nil to add one.
    let app: EveryApp?
    @State var typed: String
    @State private var on = ""
    @Environment(\.dismiss) private var dismiss

    private var computer: Engine.Member? { apps.canAdd.first { $0.id == on } ?? apps.canAdd.first }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 10) {
                Text(app.map { "Find \($0.name) for another computer" } ?? "Add an app to another computer").font(.headline)
                HStack {
                    TextField("Search", text: $typed, prompt: Text("App name, website or download link")).textFieldStyle(.roundedBorder)
                    if apps.canAdd.count > 1 {
                        Picker("On", selection: Binding(get: { computer?.id ?? "" }, set: { on = $0 })) { ForEach(apps.canAdd) { Text($0.name).tag($0.id) } }.labelsHidden().fixedSize()
                    }
                }
            }.padding([.horizontal, .top], 20)
            if let c = computer {
                List {
                    if let s = site(c) { result(s, c) }
                    let found = apps.find(typed, on: c.id)
                    ForEach(found) { result($0, c) }
                    if found.isEmpty, !typed.isEmpty {
                        Text(apps.stores[c.id] == nil ? "Getting the list of apps from \(c.name)…" : "No app by that name for \(c.name). Type its website’s address to use that, or paste the link to its Linux download (.AppImage).").foregroundStyle(.secondary)
                    }
                }.scrollContentBackground(.hidden)
                HStack {
                    Text(apps.stores[c.id].map { "\($0.count.formatted()) apps for \(c.name), from Flathub" } ?? " ").font(.caption).foregroundStyle(.secondary)
                    Spacer()
                    Button("Cancel", role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                }.padding([.horizontal, .bottom], 20).padding(.top, 8)
            }
        }.frame(width: 500, height: 440)
    }

    /// A website: the one typed, or the one this app is known to have.
    private func site(_ c: Engine.Member) -> StoreApp? {
        if let u = AppCatalog.site(typed), u.lowercased().hasSuffix(".appimage") {
            let file = URL(string: u)?.deletingPathExtension().lastPathComponent ?? ""
            return .init(id: u, name: app?.name ?? String(file.prefix { $0.isLetter || $0 == " " }), about: "This download, from \(URL(string: u)?.host() ?? ""). Add it only if you trust the site.")
        }
        if let u = AppCatalog.site(typed) { return .init(id: AppCatalog.web + u, name: app?.name ?? URL(string: u)?.host()?.replacing(/^www\./, with: "") ?? typed, about: "This website, in its own window") }
        return nil
    }

    private func result(_ s: StoreApp, _ c: Engine.Member) -> some View {
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 1) {
                Text(s.name).lineLimit(1)
                if let t = s.about, !t.isEmpty { Text(t).font(.caption).foregroundStyle(.secondary).lineLimit(2) }
                if let m = s.maker { Label("From \(m), checked by Flathub", systemImage: "checkmark.seal.fill").font(.caption).foregroundStyle(.green) }
                else if !s.id.hasPrefix("web:"), !s.id.hasPrefix("https:") { Text("Maker not checked by Flathub").font(.caption).foregroundStyle(.secondary) }
            }
            Spacer()
            Button(app == nil ? "Add" : "Use This") { apps.get(s, on: c, for: app); dismiss() }.controlSize(.small)
                .accessibilityLabel("\(app == nil ? "Add" : "Use") \(s.name)")
        }.padding(.vertical, 3)
    }
}

/// The window that finds an app, with the store of the first computer that
/// can add any. For the preview tool.
@MainActor
public func findPreview(_ typed: String) -> some View {
    let c = sampleApps()
    c.sampleStore([.init(id: "com.ktechpit.whatsie", name: "Whatsie", about: "Feature-rich WhatsApp Web client for the Linux desktop"), .init(id: "io.github.tobagin.karere", name: "Karere", about: "Chat on WhatsApp", maker: "tobagin"),
                   .init(id: "md.obsidian.Obsidian", name: "Obsidian", about: "Markdown-based knowledge base", maker: "obsidian.md")], on: "c")
    return FindApp(apps: c, app: EveryApp(id: "whatsapp", name: "WhatsApp", places: [.init(id: "", computer: "This Mac", app: "net.whatsapp.WhatsApp")]), typed: typed)
}

/// The Apps tab with sample data, for the preview tool.
@MainActor
public func appsPreview() -> some View { AppsTab(apps: sampleApps()) }

/// The Apps tab for the product pictures: apps spread over three computers.
@MainActor
public func appsProductPreview() -> some View {
    let c = AppsController(client: AdminClient(folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent"))), folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent")))
    let names = ["": "This Mac", "b": "Mac mini", "e": "Home server"]
    func app(_ name: String, _ path: String, _ ids: [String], _ id: String, web: Bool = false) -> EveryApp {
        EveryApp(id: name.lowercased(), name: name, icon: NSWorkspace.shared.icon(forFile: path).tiffRepresentation, places: ids.map { .init(id: $0, computer: names[$0]!, app: $0.isEmpty ? id : "x") }, web: web)
    }
    let list = [app("Blender", "/Applications/Blender.app", ["", "b"], "org.blenderfoundation.blender"),
                app("Firefox", "/Applications/Firefox.app", ["", "e"], "org.mozilla.firefox", web: true),
                app("LibreOffice", "/Applications/LibreOffice.app", ["", "e"], "org.libreoffice.script"),
                app("Obsidian", "/Applications/Obsidian.app", ["", "e"], "md.obsidian"),
                app("Xcode", "/Applications/Xcode.app", ["", "b"], "com.apple.dt.Xcode"),
                app("Calendar", "/System/Applications/Calendar.app", ["", "b"], "com.apple.iCal"),
                app("Notes", "/System/Applications/Notes.app", ["", "b"], "com.apple.Notes")]
    func rule(_ on: String, _ name: String) -> AppRule { AppRule(computer: on, computerName: names[on]!, app: "x", name: name, local: "x.") }
    c.showSample(list, [.init(id: "b", name: "Mac mini"), .init(id: "e", name: "Home server", system: "linux/amd64")],
                 rules: ["blender": rule("b", "Blender"), "firefox": rule("e", "Firefox"), "xcode": rule("b", "Xcode"), "libreoffice": rule("e", "LibreOffice"), "obsidian": rule("e", "Obsidian")],
                 running: ["blender": true, "firefox": true, "xcode": true], memory: ["com.apple.iCal": 210_000_000, "com.apple.Notes": 340_000_000], shares: false, sizes: [:])
    return AppsTab(apps: c)
}

@MainActor
func sampleApps() -> AppsController {
    let c = AppsController(client: AdminClient(folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent"))), folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent")))
    let mini = "b", pc = "c"
    func at(_ ids: [String]) -> [EveryApp.Place] { ids.map { .init(id: $0, computer: $0 == mini ? "Mac mini" : $0 == pc ? "Studio PC" : "This Mac", app: "x." + $0) } }
    func icon(_ path: String) -> Data? { NSWorkspace.shared.icon(forFile: path).tiffRepresentation }
    let list = [EveryApp(id: "calendar", name: "Calendar", icon: icon("/System/Applications/Calendar.app"), places: at(["", mini])),
                EveryApp(id: "chess", name: "Chess", icon: icon("/System/Applications/Chess.app"), places: at(["", mini])),
                EveryApp(id: "photos", name: "Photos", icon: icon("/System/Applications/Photos.app"), places: at(["", mini])),
                EveryApp(id: "safari", name: "Safari", icon: icon("/Applications/Safari.app"), places: at(["", mini]), web: true),
                EveryApp(id: "google chrome", name: "Google Chrome", icon: icon("/Applications/Google Chrome.app"), places: [.init(id: "", computer: "This Mac", app: "com.google.Chrome")], web: true),
                EveryApp(id: "obsidian", name: "Obsidian", icon: icon("/Applications/Obsidian.app"), places: [.init(id: "", computer: "This Mac", app: "md.obsidian")]),
                EveryApp(id: "anki", name: "Anki", icon: icon("/Applications/Anki.app"), places: [.init(id: "", computer: "This Mac", app: "net.ankiweb.dtop")]),
                EveryApp(id: "files", name: "Files", icon: nil, places: at([pc])),
                EveryApp(id: "terminal", name: "Terminal", icon: icon("/System/Applications/Utilities/Terminal.app"), places: at([""]))]
    c.showSample(list, [.init(id: mini, name: "Mac mini"), .init(id: pc, name: "Studio PC", system: "linux/amd64")],
                 rules: ["safari": AppRule(computer: mini, computerName: "Mac mini", app: "x", name: "Safari", local: "x."), "photos": AppRule(computer: mini, computerName: "Mac mini", app: "x", name: "Photos", local: "x.")],
                 running: ["photos": true], memory: ["com.google.Chrome": 2_400_000_000], shares: true, sizes: ["com.google.Chrome": 1_300_000_000, "md.obsidian": 480_000_000])
    return c
}

/// The Apps tab as it is now, with the engine in TRACE_ENGINE_STATE, once
/// every computer has answered. For the preview tool.
@MainActor
public func appsNow() -> some View {
    let c = AppsController(client: AdminClient(folder: .standard), folder: .standard)
    var done = false
    Task { await c.look(); try? await Task.sleep(for: .seconds(1)); done = true }
    while !done { RunLoop.main.run(until: Date().addingTimeInterval(0.1)) }
    for a in c.apps where a.places.count > 1 || a.here == nil { print(a.name, a.places.map(\.computer), a.places.map(\.app)) }
    print("\(c.apps.count) apps, missing: \(c.missing), using memory: \(c.memory.count), rules: \(c.rules.count)")
    return AppsTab(apps: c)
}

/// Takes the next keys pressed as an app's shortcut.
struct PickShortcut: View {
    let apps: AppsController
    let app: EveryApp
    @State private var picked: Combination?
    @State private var why: String?
    @State private var watcher: Any?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(spacing: 14) {
            Text("Press the keys to use for \(app.name)").font(.headline)
            Text(picked?.words ?? apps.shortcut(app.id)).font(.system(size: 28, weight: .medium)).foregroundStyle(picked == nil ? .secondary : .primary)
                .frame(maxWidth: .infinity).padding(.vertical, 14).background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 10))
            Text(why ?? (picked?.isFn == true && !Typist.allowed ? "macOS lets \(app.name) use fn once you allow Accessibility. Until then it’s ⌥Space." : "It works in any app. Hold it while you talk, or tap to start and tap to stop."))
                .font(.caption).foregroundStyle(.secondary).multilineTextAlignment(.center).frame(minHeight: 30)
            HStack {
                Button("Cancel", role: .cancel) { dismiss() }
                Spacer()
                Button("Use It") { if let picked { apps.setShortcut(app.id, picked); if picked.isFn, !Typist.allowed { apps.allowControl() } }; dismiss() }.buttonStyle(.borderedProminent).disabled(picked == nil)
            }
        }
        .padding(20).frame(width: 340)
        .onAppear {
            apps.picking(true)
            watcher = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .flagsChanged]) { e in
                if e.type == .keyDown, e.keyCode == 53 { dismiss(); return nil }
                switch Combination.pressed(e) {
                case .success(let c): picked = c; why = nil
                case .failure(let w): why = w.words
                case nil: return e
                }
                return nil
            }
        }
        .onDisappear { if let watcher { NSEvent.removeMonitor(watcher) }; apps.picking(false) }
    }
}
