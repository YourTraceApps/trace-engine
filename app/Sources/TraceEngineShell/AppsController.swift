import AppKit
import Observation
import TraceEngineCore
import TraceEngineWindows

/// An app on one or more of the person's computers.
struct EveryApp: Identifiable {
    /// Where it is: a computer's ID, or "" for this Mac, and its ID there.
    struct Place: Identifiable, Hashable { let id: String, computer: String, app: String }
    /// Its name in small letters: the same app has other IDs on other systems.
    let id: String
    let name: String
    var icon: Data?
    var places: [Place]
    var web = false
    var here: Place? { places.first { $0.id.isEmpty } }
}

/// The person's choice that an app runs on another computer. It has all it
/// takes to open the app, so it works before any computer has been asked.
struct AppRule: Codable, Equatable { var computer: String, computerName: String, app: String, name: String, local: String?
    /// Whether it may hear this Mac's microphone. Nil until it has asked.
    var hears: Bool? = nil
    /// False when the person doesn't want its shortcut to work here.
    var anywhere: Bool? = nil
    /// The shortcut the person picked for it.
    var keys: Combination? = nil
}

/// The person's choice that links they click open in a browser that runs on
/// another computer. `before` is the browser macOS used until then.
struct LinkChoice: Codable, Equatable { var app: String, before: String }

/// Every app on the person's computers, where each one runs, and the ones
/// open now.
@MainActor
@Observable
final class AppsController {
    private(set) var apps: [EveryApp] = []
    private(set) var computers: [Engine.Member] = []
    /// Why a computer's apps aren't in the list, by its name.
    private(set) var missing: [(name: String, why: String)] = []
    private(set) var rules: [String: AppRule] = [:]
    private(set) var links: LinkChoice?
    private(set) var looking = false
    private(set) var problem: String?
    /// Apps running on another computer and shown here, by key, and whether
    /// the window has come.
    private(set) var running: [String: Bool] = [:]
    /// Memory each app open on this Mac uses, by bundle ID.
    private(set) var memory: [String: Int64] = [:]
    /// The apps open on this Mac now, by bundle ID.
    private(set) var openIDs: Set<String> = []
    /// Whether other computers may use this Mac's apps, and what macOS allows.
    private(set) var shares = false
    private(set) var canSee = true
    private(set) var canControl = true
    /// How big each app on this Mac is, by bundle ID.
    private(set) var sizes: [String: Int64] = [:]
    /// Apps being added to another computer now, by key, and to which.
    private(set) var adding: [String: String] = [:]
    /// Every app each other computer can add, by its ID, and the same by name.
    private(set) var stores: [String: [StoreApp]] = [:]
    private var byName: [String: [String: [StoreApp]]] = [:]
    /// How many of this Mac's apps other computers are using now.
    private(set) var lent = 0

    /// Computers that aren't letting apps run on them, by ID.
    private var closed: Set<String> = []

    @ObservationIgnored private let client: AdminClient
    @ObservationIgnored private let folder: StateFolder
    @ObservationIgnored private var sessions: [String: any FarWindow] = [:]
    @ObservationIgnored private var host: HostWaiting?
    @ObservationIgnored private var watchers: [any NSObjectProtocol] = []
    /// Apps held still as they start here, until they have opened elsewhere.
    @ObservationIgnored private var held: Set<pid_t> = []
    @ObservationIgnored private var sample = false
    @ObservationIgnored private var icons: [String: Data] = [:]
    @ObservationIgnored private var settingBrowser = false
    /// The history's ID for each app open on another computer, by key.
    @ObservationIgnored private var uses: [String: Task<Int?, Never>] = [:]
    /// Apps the person asked to open here whatever the rule, by bundle ID.
    @ObservationIgnored private var hereOnce: Set<String> = []

    init(client: AdminClient, folder: StateFolder) {
        self.client = client; self.folder = folder
        if let d = try? Data(contentsOf: rulesFile), let r = try? JSONDecoder().decode([String: AppRule].self, from: d) { rules = r }
        if let d = try? Data(contentsOf: linksFile) { links = try? JSONDecoder().decode(LinkChoice.self, from: d) }
    }
    private var linksFile: URL { folder.url.appendingPathComponent("app-links.json") }
    private var rulesFile: URL { folder.url.appendingPathComponent("app-rules.json") }
    private var engine: Engine? {
        guard let rf = folder.runFile(), let secret = folder.adminSecret(), let port = UInt16(exactly: rf.port) else { return nil }
        return Engine(port: port, secret: secret)
    }

    func start() {
        arm()
        Task { // ready before its shortcut is first pressed
            for _ in 0..<20 where engine == nil { try? await Task.sleep(for: .seconds(1)) }
            try? await Task.sleep(for: .seconds(2))
            for (key, r) in rules where usedAnywhere(key) && sessions[key] == nil { show(key, r, icon: nil, quietly: true) }
        }
        for r in rules.values { // held by a run that ended too soon
            for a in r.local.map(NSRunningApplication.runningApplications(withBundleIdentifier:)) ?? [] where a.processIdentifier > 0 { kill(a.processIdentifier, SIGCONT) }
        }
        for (name, starting) in [(NSWorkspace.willLaunchApplicationNotification, true), (NSWorkspace.didLaunchApplicationNotification, false)] {
            watchers.append(NSWorkspace.shared.notificationCenter.addObserver(forName: name, object: nil, queue: .main) { [weak self] n in
                guard let app = n.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication else { return }
                let pid = app.processIdentifier, id = app.bundleIdentifier
                MainActor.assumeIsolated { self?.launched(pid, id, starting: starting) }
            })
        }
        Task { // the gateway may still be starting
            for _ in 0..<20 {
                if let on = try? await client.sharesApps() { shares = on; host(on); return }
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }
    func stop() {
        watchers.forEach(NSWorkspace.shared.notificationCenter.removeObserver)
        for pid in held { kill(pid, SIGCONT) }
        host?.stop(); host = nil
    }

    func showSample(_ apps: [EveryApp], _ computers: [Engine.Member], rules: [String: AppRule], running: [String: Bool], memory: [String: Int64], shares: Bool, sizes: [String: Int64] = [:]) {
        sample = true; self.sizes = sizes
        self.apps = apps; self.computers = computers; self.rules = rules; self.running = running; self.memory = memory; self.shares = shares
    }

    func sampleStore(_ all: [StoreApp], on computer: String) { stores[computer] = all; byName[computer] = AppCatalog.index(all) }

    // MARK: The list

    /// What makes two apps the same one. Linux gives some a longer name.
    static func key(_ name: String) -> String {
        var k = name.lowercased()
        for end in [" web browser", " esr", ".app"] where k.hasSuffix(end) { k.removeLast(end.count) }
        return k
    }

    func look() async {
        guard !sample, !looking else { return }
        looking = true
        defer { looking = false }
        canSee = AppHost.canSee; canControl = AppHost.canControl
        let mine = await Task.detached { AppHost.installed() }.value
        var found: [String: EveryApp] = [:]
        func add(_ list: [RemoteApp], _ id: String, _ computer: String) {
            for a in list where !a.name.hasPrefix(".") { // helpers
                var key = Self.key(a.name)
                // The same app can have another name on Linux.
                if !id.isEmpty, let k = AppCatalog.mac(a.id).compactMap({ mac in mine.first { $0.id == mac } }).first { key = Self.key(k.name) }
                let place = EveryApp.Place(id: id, computer: computer, app: a.id)
                if found[key] == nil { found[key] = EveryApp(id: key, name: a.name, icon: a.icon, places: [place], web: a.web == true) }
                if a.web == true { found[key]?.web = true }
                if found[key]?.places.contains(where: { $0.id == id }) == false { found[key]?.places.append(place); if found[key]?.icon == nil { found[key]?.icon = a.icon } }
            }
        }
        func sort() { apps = found.values.sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending } }
        add(mine, "", "This Mac")
        if apps.isEmpty { sort() }
        weigh(); measure()
        guard let engine, let members = try? await engine.members() else { sort(); return }
        computers = members
        var gone: [(String, String)] = [], shut: Set<String> = [], lists: [String: [RemoteApp]] = [:]
        await withTaskGroup(of: (Engine.Member, Result<[RemoteApp], AppsProblem>).self) { group in
            for m in members { group.addTask { (m, await engine.apps(on: m.id)) } }
            for await (m, r) in group {
                switch r {
                case .success(let list): lists[m.id] = list
                case .failure(let p): gone.append((m.name, p.words)); shut.insert(m.id)
                }
            }
        }
        // In the same order each time, whoever answered first: an app with no
        // choice made yet opens on the first.
        for m in members.sorted(by: { $0.name.localizedStandardCompare($1.name) == .orderedAscending }) { add(lists[m.id] ?? [], m.id, m.name) }
        // Chosen apps that no computer has just named: web versions, and any
        // on a computer that is away.
        for (key, r) in rules where found[key] == nil && (lists[r.computer] == nil || r.app.hasPrefix(AppCatalog.web)) {
            found[key] = EveryApp(id: key, name: r.name, places: [.init(id: r.computer, computer: r.computerName, app: r.app)])
        }
        closed = shut
        missing = gone.sorted { $0.0 < $1.0 }.map { (name: $0.0, why: $0.1) }
        sort()
        for m in members where m.system.hasPrefix("linux/") && !shut.contains(m.id) && stores[m.id] == nil {
            Task {
                let all = await engine.store(on: m.id)
                if !all.isEmpty { byName[m.id] = AppCatalog.index(all); stores[m.id] = all }
            }
        }
    }

    /// Computers that can add apps when asked.
    var canAdd: [Engine.Member] { computers.filter { $0.system.hasPrefix("linux/") && !closed.contains($0.id) } }

    /// What a computer can add that fits what was typed, the closest first.
    func find(_ typed: String, on computer: String) -> [StoreApp] {
        let q = typed.trimmingCharacters(in: .whitespaces), p = AppCatalog.plain(q)
        guard !p.isEmpty else { return [] }
        var ranked: [(Int, StoreApp)] = []
        for a in stores[computer] ?? [] {
            let n = AppCatalog.plain(a.name)
            if n == p { ranked.append((0, a)) } else if n.hasPrefix(p) { ranked.append((1, a)) } else if n.contains(p) { ranked.append((2, a)) }
            else if a.about?.localizedCaseInsensitiveContains(q) == true { ranked.append((3, a)) }
        }
        return ranked.sorted { ($0.0, $0.1.name.lowercased()) < ($1.0, $1.1.name.lowercased()) }.prefix(40).map(\.1)
    }

    /// Adds what the person picked to a computer: for the app on this Mac it
    /// stands in for, or as an app of its own.
    func get(_ s: StoreApp, on c: Engine.Member, for a: EveryApp?) {
        let app = a ?? EveryApp(id: Self.key(s.name), name: s.name, places: [.init(id: c.id, computer: c.name, app: s.id)])
        move(app, to: Target(id: c.id, computer: c.name, app: s.id, add: true))
    }

    /// How much memory the apps open on this Mac use, their helpers included.
    func weigh() {
        guard !sample else { return }
        if Typist.allowed != couldType { couldType.toggle(); arm() } // the fn key needs it
        matchBrowser()
        let open: [(String, String)] = NSWorkspace.shared.runningApplications.compactMap { a in
            guard let id = a.bundleIdentifier, let path = a.bundleURL?.path, a.activationPolicy == .regular else { return nil }
            return (id, path + "/")
        }
        openIDs = Set(open.map(\.0))
        Task {
            memory = await Task.detached {
                var pids = [pid_t](repeating: 0, count: 8192), sums: [String: Int64] = [:]
                let n = Int(proc_listallpids(&pids, Int32(pids.count * MemoryLayout<pid_t>.size)))
                for pid in pids.prefix(max(0, n)) where pid > 0 {
                    var path = [CChar](repeating: 0, count: 4096)
                    guard proc_pidpath(pid, &path, UInt32(path.count)) > 0 else { continue }
                    let p = String(decoding: path.prefix { $0 != 0 }.map { UInt8(bitPattern: $0) }, as: UTF8.self)
                    guard let (id, _) = open.first(where: { p.hasPrefix($0.1) }) else { continue }
                    var use = rusage_info_v4()
                    let ok = withUnsafeMutablePointer(to: &use) { u in u.withMemoryRebound(to: rusage_info_t?.self, capacity: 1) { proc_pid_rusage(pid, RUSAGE_INFO_V4, $0) } }
                    if ok == 0 { sums[id, default: 0] += Int64(use.ri_phys_footprint) }
                }
                return sums
            }.value
        }
    }

    /// How much of this Mac's storage each app takes. Looked at once.
    private func measure() {
        guard sizes.isEmpty else { return }
        let ids = apps.compactMap(\.here?.app)
        Task {
            sizes = await Task.detached(priority: .utility) {
                var out: [String: Int64] = [:]
                for id in ids {
                    guard let at = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id), !at.path.hasPrefix("/System/"),
                          let files = FileManager.default.enumerator(at: at, includingPropertiesForKeys: [.totalFileAllocatedSizeKey]) else { continue }
                    var n: Int64 = 0
                    while let f = files.nextObject() as? URL { n += Int64((try? f.resourceValues(forKeys: [.totalFileAllocatedSizeKey]))?.totalFileAllocatedSize ?? 0) }
                    out[id] = n
                }
                return out
            }.value
        }
    }

    // MARK: Moving an app

    /// Another computer an app can move to. `add` is set when the app has to
    /// be added there first.
    struct Target: Identifiable, Hashable { let id: String, computer: String, app: String, add: Bool
        var web: Bool { app.hasPrefix(AppCatalog.web) }
    }

    func targets(_ a: EveryApp) -> [Target] {
        guard let here = a.here else { return [] }
        let there = a.places.filter { !$0.id.isEmpty }.map { Target(id: $0.id, computer: $0.computer, app: $0.app, add: false) }
        let could = computers.compactMap { c in
            there.contains { $0.id == c.id } || closed.contains(c.id) ? nil : AppCatalog.adds(here.app, named: a.name, on: c.system, from: byName[c.id] ?? [:]).first.map { Target(id: c.id, computer: c.name, app: $0.id, add: true) }
        }
        return there + could
    }

    /// Takes an app that isn't on this Mac off the list. It stays on the
    /// other computer.
    func forget(_ a: EveryApp) {
        choose(a, .init(id: "", computer: "", app: ""))
        if a.places.allSatisfy({ $0.app.hasPrefix(AppCatalog.web) }) { apps.removeAll { $0.id == a.id } }
    }

    /// Whether the app runs as its web version where it is now.
    func runsOnWeb(_ a: EveryApp) -> Bool { rules[a.id]?.app.hasPrefix(AppCatalog.web) == true }

    /// The person's pick from every computer the app can run on: "" is this
    /// Mac.
    func pick(_ a: EveryApp, _ id: String) {
        guard id != place(a).id else { return }
        if let t = targets(a).first(where: { $0.id == id }) { move(a, to: t) } else if let p = a.places.first(where: { $0.id == id }) { choose(a, p) }
    }

    /// Makes an app run on another computer from now on, adding it there
    /// first if it has to.
    func move(_ a: EveryApp, to t: Target) {
        guard adding[a.id] == nil else { return }
        let place = EveryApp.Place(id: t.id, computer: t.computer, app: t.app)
        guard t.add else { return choose(a, place) }
        guard let engine else { problem = "Trace Engine isn’t running."; return }
        problem = nil; adding[a.id] = t.computer
        Task {
            let why = await engine.install(t.app, on: t.id)
            adding[a.id] = nil
            if let why { problem = "\(a.name) couldn’t be added to \(t.computer). \(why.words)"; return }
            choose(a, place)
            _ = try? await client.used(.added, app: a.name, on: t.computer)
            await look()
        }
    }

    // MARK: Bringing logins

    /// The key of the app whose logins are being copied now, and the ones done.
    private(set) var bringing: String?
    private(set) var brought: Set<String> = []

    /// Whether the person's logins can go with this app: Firefox keeps them
    /// in files that read the same on every system.
    func canBring(_ a: EveryApp) -> Bool {
        a.here?.app == "org.mozilla.firefox" && computers.first { $0.id == rules[a.id]?.computer }?.system.hasPrefix("linux/") == true
    }

    func bringLogins(_ a: EveryApp) {
        guard bringing == nil, let r = rules[a.id], let engine else { return }
        problem = nil
        guard NSRunningApplication.runningApplications(withBundleIdentifier: "org.mozilla.firefox").isEmpty else {
            problem = "Quit Firefox on this Mac first, so its logins can be copied whole."; return
        }
        guard running[a.id] == nil else { problem = "Close Firefox’s window first, then bring your logins."; return }
        guard let from = Self.firefoxProfile() else { problem = "No Firefox logins were found on this Mac."; return }
        let files = ["cookies.sqlite", "cookies.sqlite-wal", "key4.db", "logins.json", "logins.db", "logins.db-wal", "places.sqlite", "places.sqlite-wal"]
            .map { from.appending(path: $0) }.filter { FileManager.default.isReadableFile(atPath: $0.path) }
        guard !files.isEmpty else { problem = "No Firefox logins were found on this Mac."; return }
        bringing = a.id
        Task {
            let why = await engine.bring(files, to: r.app, on: r.computer)
            bringing = nil
            if let why { problem = "Your logins couldn’t be brought to \(r.computerName). \(why.words)" } else { brought.insert(a.id) }
        }
    }

    /// The profile Firefox opens with.
    private static func firefoxProfile() -> URL? {
        let base = URL.libraryDirectory.appending(path: "Application Support/Firefox")
        guard let ini = try? String(contentsOf: base.appending(path: "profiles.ini"), encoding: .utf8) else { return nil }
        var install: String?, plain: String?, path = "", section = ""
        for line in ini.split(whereSeparator: \.isNewline) {
            if line.hasPrefix("[") { section = String(line); path = "" }
            if line.hasPrefix("Path=") { path = String(line.dropFirst(5)) }
            if section.hasPrefix("[Install"), line.hasPrefix("Default=") { install = install ?? String(line.dropFirst(8)) }
            if section.hasPrefix("[Profile"), line == "Default=1" { plain = path }
        }
        guard let p = install ?? plain, !p.isEmpty else { return nil }
        return p.hasPrefix("/") ? URL(filePath: p) : base.appending(path: p)
    }

    // MARK: Where an app runs

    /// The computer an app runs on: the person's choice, else this Mac if it
    /// is here, else the first that has it.
    func place(_ a: EveryApp) -> EveryApp.Place {
        if let r = rules[a.id] { return .init(id: r.computer, computer: r.computerName, app: r.app) }
        return a.here ?? a.places[0]
    }

    func choose(_ a: EveryApp, _ p: EveryApp.Place) {
        rules[a.id] = p.id.isEmpty ? nil : AppRule(computer: p.id, computerName: p.computer, app: p.app, name: a.name, local: a.here?.app)
        guard !sample else { return }
        sessions[a.id]?.quit() // one still open on the computer it was on
        weigh(); keepRules(); arm()
        if let r = rules[a.id], usedAnywhere(a.id) { show(a.id, r, icon: a.icon, instead: a.here.flatMap { NSRunningApplication.runningApplications(withBundleIdentifier: $0.app).first }) }
        // Links follow the browser macOS uses: away with it, and back.
        guard a.web, let here = a.here?.app else { return }
        if !p.id.isEmpty, !opensLinks(a), Self.browser() == here { setOpensLinks(a, true) }
        if p.id.isEmpty, opensLinks(a) { setOpensLinks(a, false) }
    }

    private func keepRules() {
        do { try JSONEncoder().encode(rules).write(to: rulesFile, options: .atomic) } catch { problem = "That choice couldn’t be saved." }
    }

    // MARK: Apps used from any other

    @ObservationIgnored private var shortcuts: [String: Shortcut] = [:]
    /// When each one was last asked for something. Only then may it type.
    @ObservationIgnored private var asked: [String: ContinuousClock.Instant] = [:]
    @ObservationIgnored private var asking: Set<String> = []
    @ObservationIgnored private var armed: [String: String] = [:]

    /// Whether the app can be used from any other, and whether it is.
    func canUseAnywhere(_ key: String) -> Bool { AppCatalog.anywhere[key] != nil && rules[key].map { !$0.app.hasPrefix(AppCatalog.web) } == true }
    func usedAnywhere(_ key: String) -> Bool { canUseAnywhere(key) && rules[key]?.anywhere != false }
    func useAnywhere(_ key: String, _ on: Bool) { rules[key]?.anywhere = on; keepRules(); sessions[key]?.quit(); arm() }
    func hears(_ key: String) -> Bool { rules[key]?.hears == true }
    func setHears(_ key: String, _ on: Bool) { rules[key]?.hears = on; keepRules() }
    /// The combination to press on this Mac, in words.
    func shortcut(_ key: String) -> String { combination(key)?.words ?? "" }
    private func combination(_ key: String) -> Combination? {
        if let k = rules[key]?.keys, !k.isFn || Typist.allowed { return k }
        return AppCatalog.anywhere[key].map { Combination.chosen(in: $0.settings) }
    }
    func setShortcut(_ key: String, _ c: Combination) { rules[key]?.keys = c; keepRules() }
    /// While the person picks one, none of them acts.
    func picking(_ on: Bool) {
        if on { shortcuts.values.forEach { $0.stop() }; shortcuts = [:] } else { arm() }
    }
    let pill = Pill()
    /// Pressed while it was still opening: it begins as soon as it has.
    @ObservationIgnored private var early: Set<String> = []

    private func pressed(_ key: String, _ down: Bool) {
        guard let r = rules[key] else { return }
        asked[key] = .now
        if let s = sessions[key] as? AppSession, running[key] == true { return s.talk(down) }
        guard down else { return }
        early.insert(key); pill.show(.opening, r.name, for: .seconds(60))
        if sessions[key] == nil { show(key, r, icon: icon(key), quietly: true) }
    }

    /// Takes the shortcuts of the apps used this way.
    @ObservationIgnored private var couldType = Typist.allowed
    private func arm() {
        guard !sample else { return }
        for key in shortcuts.keys where !usedAnywhere(key) || armed[key] != shortcut(key) { shortcuts.removeValue(forKey: key)?.stop() }
        for (key, r) in rules where usedAnywhere(key) && shortcuts[key] == nil {
            guard let c = combination(key) else { continue }
            armed[key] = c.words
            shortcuts[key] = Shortcut(key: c.key, modifiers: c.modifiers) { [weak self] down in self?.pressed(key, down) }
            if shortcuts[key] == nil { problem = "Another app on this Mac uses \(c.words). Quit \(r.name) on this Mac, or that app, and open \(r.name) again." }
        }
    }

    /// Asks once for each app.
    private func mayHear(_ key: String) async -> Bool {
        guard let r = rules[key] else { return false }
        if let h = r.hears { return h }
        guard asking.insert(key).inserted else { return false }
        defer { asking.remove(key) }
        let a = NSAlert()
        a.messageText = "Let \(r.name) hear this Mac’s microphone?"
        a.informativeText = "It runs on \(r.computerName). The sound goes straight there over the encrypted connection between your computers, and only while \(r.name) is recording."
        a.addButton(withTitle: "Allow"); a.addButton(withTitle: "Don’t Allow")
        NSApp.activate()
        let yes = a.runModal() == .alertFirstButtonReturn
        setHears(key, yes)
        return yes
    }

    private func write(_ text: String, from key: String) {
        // Nothing on another computer types here unless it was just asked to.
        guard usedAnywhere(key), let at = asked[key], at.duration(to: .now) < .seconds(300) else { return }
        if !Typist.type(text) {
            pill.show(.note("Copied. Allow Accessibility to have it typed for you"), rules[key]?.name ?? "", for: .seconds(6))
            AppHost.askToControl()
        } else { pill.hide() }
    }

    /// Keeps to what the person chose in System Settings, where the web
    /// browser can be changed too.
    private func matchBrowser() {
        guard !sample, !settingBrowser else { return }
        let ours = Self.browser() == Bundle.main.bundleIdentifier
        if !ours, let l = links, !l.app.isEmpty { keepLinks(.init(app: "", before: l.before)) }
        if ours, links?.app.isEmpty != false {
            let moved = apps.filter { $0.web && rules[$0.id] != nil }
            if moved.count == 1 { keepLinks(.init(app: moved[0].id, before: links?.before ?? "com.apple.Safari")) }
        }
    }

    func open(_ a: EveryApp) {
        let p = place(a)
        if p.id.isEmpty { openHere(p.app) } else { show(a.id, AppRule(computer: p.id, computerName: p.computer, app: p.app, name: a.name, local: a.here?.app), icon: a.icon) }
    }

    /// An app's icon, for the menu, which shows before any list is made.
    func icon(_ key: String) -> Data? {
        if let i = apps.first(where: { $0.id == key })?.icon { return i }
        guard let id = rules[key]?.local, let at = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id) else { return nil }
        if let i = icons[id] { return i }
        icons[id] = NSWorkspace.shared.icon(forFile: at.path).tiffRepresentation
        return icons[id]
    }

    /// Opens it here this once, whatever the rule.
    func openHere(_ bundleID: String) {
        guard let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: bundleID) else { problem = "That app isn’t on this Mac any more."; return }
        hereOnce.insert(bundleID)
        NSWorkspace.shared.openApplication(at: url, configuration: .init())
    }

    /// From an icon made by addIcon. Any web page can ask for such a link, so
    /// it only opens apps the person has chosen to run elsewhere.
    func open(key: String) { if let r = rules[key] { show(key, r, icon: nil) } }

    // MARK: Links

    private static let web = URL(string: "https://example.com")!
    private static func browser() -> String? { NSWorkspace.shared.urlForApplication(toOpen: web).flatMap { Bundle(url: $0)?.bundleIdentifier } }

    /// Whether links the person clicks open in this browser.
    func opensLinks(_ a: EveryApp) -> Bool { links?.app == a.id }

    /// Links go to whichever app macOS has as the web browser, so Trace Engine
    /// takes that place and passes them on. macOS asks the person first.
    func setOpensLinks(_ a: EveryApp, _ on: Bool) {
        let mine = Bundle.main.bundleIdentifier
        guard !sample, let was = on ? Self.browser() : links?.before else { return }
        let before = was == mine ? links?.before ?? "com.apple.Safari" : was
        let to = on ? Bundle.main.bundleURL : NSWorkspace.shared.urlForApplication(withBundleIdentifier: before)
        guard let to else { return keepLinks(.init(app: "", before: before)) }
        if on, rules[a.id] == nil { choose(a, place(a)) } // links go where the rule says
        keepLinks(.init(app: on ? a.id : "", before: before))
        settingBrowser = true // macOS is asking the person
        Task {
            defer { settingBrowser = false }
            if on || Self.browser() == mine { try? await NSWorkspace.shared.setDefaultApplication(at: to, toOpenURLsWithScheme: "http") }
            if on, Self.browser() != mine { keepLinks(.init(app: "", before: before)) } // they said no
        }
    }
    /// Without an app it still says where links went before, so they have
    /// somewhere to go if macOS still sends them here.
    private func keepLinks(_ c: LinkChoice) {
        links = c
        if let d = try? JSONEncoder().encode(c) { try? d.write(to: linksFile, options: .atomic) }
    }

    /// A link the person clicked in any app on this Mac.
    func visit(_ page: URL) {
        // A page served by this Mac itself, such as the end of a sign-in for
        // an app here, is not there on another computer.
        let host = page.host()?.lowercased() ?? "", here = ["localhost", "127.0.0.1", "[::1]", "::1"].contains(host) || host.hasSuffix(".localhost")
        guard !here, let key = links?.app, let r = rules[key] else { return visitHere(page) }
        show(key, r, icon: nil, page: page)
    }
    private func visitHere(_ page: URL) {
        let mine = Bundle.main.bundleIdentifier
        let ids = [links.flatMap { rules[$0.app]?.local }, links?.before, "com.apple.Safari"].compactMap { $0 }.filter { $0 != mine && !$0.isEmpty }
        guard let (id, at) = ids.lazy.compactMap({ i in NSWorkspace.shared.urlForApplication(withBundleIdentifier: i).map { (i, $0) } }).first else { return }
        if NSRunningApplication.runningApplications(withBundleIdentifier: id).isEmpty { hereOnce.insert(id) }
        NSWorkspace.shared.open([page], withApplicationAt: at, configuration: NSWorkspace.OpenConfiguration())
    }

    private func show(_ key: String, _ r: AppRule, icon: Data?, instead local: NSRunningApplication? = nil, page: URL? = nil, quietly: Bool = false) {
        if let s = sessions[key] { if let page { s.visit(page) } else { s.show() }; close(local); return }
        guard let engine else { problem = "Trace Engine isn’t running."; carryOn(local); if let page { visitHere(page) }; return }
        problem = nil
        let s = window(key, r, icon: icon, engine: engine, quietly: quietly)
        sessions[key] = s; running[key] = false
        if let page { s.visit(page) }
        s.opened = { [weak self] in
            guard let self else { return }
            running[key] = true; dock(quietly); close(local)
            if early.remove(key) != nil { (sessions[key] as? AppSession)?.talk(true) }
            Task { try? await Task.sleep(for: .seconds(1)); self.arm() } // its shortcut is free once the one here has quit
            uses[key] = Task { [client] in try? await client.used(.app, app: r.name, on: r.computerName) }
        }
        s.ended = { [weak self, weak s] why in
            guard let self else { return }
            let pages = s?.pages ?? []
            let came = running[key] == true
            sessions[key] = nil; running[key] = nil; dock()
            if let use = uses.removeValue(forKey: key) { Task { [client] in if let id = await use.value { try? await client.useEnded(id) } } }
            problem = why
            if early.remove(key) != nil { pill.show(.note(why ?? "\(r.name) couldn’t open"), r.name, for: .seconds(5)) } else if usedAnywhere(key) { pill.hide() }
            // It couldn't open there: the one here carries on.
            if !came { carryOn(local) }
            if !came { pages.forEach(visitHere) }
        }
    }

    /// The window an app from another computer is shown in: an app of its own,
    /// so macOS calls it by its name. One used from any other stays in this
    /// app, which is allowed to hear and to type.
    private func window(_ key: String, _ r: AppRule, icon: Data?, engine: Engine, quietly: Bool) -> any FarWindow {
        let icon = icon ?? self.icon(key)
        let program = Bundle.main.bundleURL.appending(path: "Contents/Helpers/TraceEngineWindowApp")
        if !usedAnywhere(key), FileManager.default.isExecutableFile(atPath: program.path) {
            return WindowApp(.init(state: folder.url.path, key: key, computer: r.computer, computerName: r.computerName, app: r.app, name: r.name), icon: icon, program: program)
        }
        let s = AppSession(engine: engine, computer: r.computer, named: r.computerName, app: RemoteApp(id: r.app, name: r.name, icon: icon), anywhere: usedAnywhere(key), quietly: quietly)
        s.hears = { [weak self] in await self?.mayHear(key) == true }
        s.typed = { [weak self] t in self?.write(t, from: key) }
        s.putAway = { DockIcon.update() }
        s.level = { [weak self] l in self?.pill.heard(l) }
        s.listens = { [weak self, weak s] on in
            guard let self else { return }
            // Begun in its own window counts as asking, too.
            asked[key] = .now
            pill.cancel = { [weak self] in s?.escape(); self?.pill.hide() }
            if on { pill.show(.listening, r.name) } else if pill.showing == .listening { pill.show(.writing, r.name, for: .seconds(25)) }
        }
        return s
    }

    /// While an app from another computer is open there is something to switch
    /// to, so Trace Engine is in the Dock, wearing that app's icon.
    private func dock(_ quietly: Bool = false) {
        let open = sessions.filter { running[$0.key] == true && $0.value is AppSession }
        DockIcon.update()
        let key = open.count == 1 ? open.first?.key : nil
        NSApp.applicationIconImage = key.flatMap { k in apps.first { $0.id == k }?.icon }.flatMap { NSImage(data: $0) }
        if !open.isEmpty, !quietly { NSApp.activate() }
    }

    /// An app has just opened on this Mac. If the person runs it on another
    /// computer, it opens there, and closes here once it has.
    ///
    /// It is held still from the moment it starts, before it has a window, so
    /// nothing of it is seen here.
    private func launched(_ pid: pid_t, _ bundleID: String?, starting: Bool) {
        guard pid > 0, let id = bundleID, !held.contains(pid),
              let (key, rule) = rules.first(where: { $0.value.local == id }).map({ ($0.key, $0.value) }) else { return }
        if AppHost.opening.contains(id) { return }
        if hereOnce.contains(id) { if !starting { hereOnce.remove(id) }; return }
        guard let app = NSRunningApplication(processIdentifier: pid) else { return } // seen again once it has started
        if starting {
            guard kill(pid, SIGSTOP) == 0 else { return }
            held.insert(pid)
            // Whatever goes wrong, it isn't left like this.
            Task { [weak self] in try? await Task.sleep(for: .seconds(60)); self?.carryOn(app) }
        } else { app.hide() }
        show(key, rule, icon: nil, instead: app)
    }

    /// Ends the copy of an app here, now that it is open elsewhere. One held
    /// since it started has nothing to save.
    private func close(_ local: NSRunningApplication?) {
        guard let local else { return }
        if held.remove(local.processIdentifier) != nil { kill(local.processIdentifier, SIGKILL) } else { local.terminate() }
    }
    /// Lets the copy here open after all.
    private func carryOn(_ local: NSRunningApplication?) {
        guard let local, !local.isTerminated else { return }
        let pid = local.processIdentifier
        if held.remove(pid) != nil {
            if let id = local.bundleIdentifier { hereOnce.insert(id) }
            kill(pid, SIGCONT)
        } else if local.isHidden { local.unhide(); local.activate() }
    }

    /// Whether the app is open on this Mac now though it runs elsewhere: a
    /// rule acts when an app opens, so one already open stays where it is.
    func openHereStill(_ a: EveryApp) -> Bool {
        guard rules[a.id] != nil, let id = a.here?.app else { return false }
        return openIDs.contains(id)
    }

    /// Opens it on the computer chosen for it, and closes it here once that
    /// has worked. It is asked to quit as usual, so it can offer to save.
    func moveNow(_ a: EveryApp) {
        guard let r = rules[a.id], let id = a.here?.app else { return }
        show(a.id, r, icon: a.icon, instead: NSRunningApplication.runningApplications(withBundleIdentifier: id).first)
    }

    // MARK: An icon for an app that isn't on this Mac

    /// This app's own links. A preview build has another, to stay apart.
    private static let scheme = ((Bundle.main.infoDictionary?["CFBundleURLTypes"] as? [[String: Any]])?.first?["CFBundleURLSchemes"] as? [String])?.first ?? "traceengine"
    static let iconFolder = URL.homeDirectory.appending(path: "Applications")
    private func iconURL(_ r: AppRule) -> URL { Self.iconFolder.appending(path: "\(r.name.replacing("/", with: "-")) on \(r.computerName.replacing("/", with: "-")).app") }
    func hasIcon(_ a: EveryApp) -> Bool { rules[a.id].map { FileManager.default.fileExists(atPath: iconURL($0).path) } ?? false }

    /// Makes a small app in the person's own Applications folder that opens
    /// this one, for Spotlight, Launchpad and the Dock.
    func addIcon(_ a: EveryApp) {
        choose(a, place(a)) // the icon opens what the rule says
        guard let r = rules[a.id] else { return }
        let at = iconURL(r), fm = FileManager.default
        do {
            if fm.fileExists(atPath: at.path) { return }
            let dir = at.appending(path: "Contents/MacOS")
            try fm.createDirectory(at: dir, withIntermediateDirectories: true)
            let link = "\(Self.scheme)://app/" + (a.id.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? "")
            try "#!/bin/sh\nexec /usr/bin/open '\(link)'\n".write(to: dir.appending(path: "open"), atomically: true, encoding: .utf8)
            try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: dir.appending(path: "open").path)
            let id = "com.thomaspeel.traceengine.app." + String(a.id.unicodeScalars.map { $0.isASCII && $0.properties.isAlphabetic ? Character($0) : "-" })
            let info: [String: Any] = ["CFBundleName": r.name, "CFBundleIdentifier": id, "CFBundleExecutable": "open", "CFBundlePackageType": "APPL", "LSUIElement": true, "CFBundleShortVersionString": "1"]
            try PropertyListSerialization.data(fromPropertyList: info, format: .xml, options: 0).write(to: at.appending(path: "Contents/Info.plist"))
            if let d = a.icon, let i = NSImage(data: d) { NSWorkspace.shared.setIcon(i, forFile: at.path) }
            problem = nil
        } catch { problem = "The icon couldn’t be made." }
    }
    func removeIcon(_ a: EveryApp) {
        guard let r = rules[a.id] else { return }
        NSWorkspace.shared.recycle([iconURL(r)])
    }

    // MARK: Letting other computers use this Mac's apps

    func setShares(_ on: Bool) {
        shares = on
        guard !sample else { return }
        Task {
            do { try await client.setSharesApps(on); host(on) } catch { shares = !on; problem = "That couldn’t be changed. Try again." }
        }
    }
    private func host(_ on: Bool) {
        host?.stop(); host = nil; lent = 0
        guard on, let engine else { return }
        host = HostWaiting(engine: engine, front: true)
        host?.inUse = { [weak self] n in self?.lent = n }
    }
    func allowSeeing() { AppHost.askToSee(); recheck() }
    func allowControl() { AppHost.askToControl(); recheck() }
    private func recheck() {
        Task { for _ in 0..<60 { try? await Task.sleep(for: .seconds(1)); canSee = AppHost.canSee; canControl = AppHost.canControl; if canSee && canControl { return } } }
    }
}

/// An app on another computer, shown here.
@MainActor
protocol FarWindow: AnyObject {
    var opened: (() -> Void)? { get set }
    var ended: ((String?) -> Void)? { get set }
    var pages: [URL] { get }
    func show()
    func visit(_ page: URL)
    func quit()
}
extension AppSession: FarWindow {}
extension WindowApp: FarWindow {}
