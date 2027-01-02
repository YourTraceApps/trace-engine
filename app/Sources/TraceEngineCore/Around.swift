import Foundation

/// The computers on this network: the ones that can be connected now, and
/// the others seen there.
public struct Around: Decodable, Sendable, Equatable {
    public var computers: [NearbyComputer]
    public var others: [NearbyComputer]
    public init(computers: [NearbyComputer] = [], others: [NearbyComputer] = []) {
        self.computers = computers; self.others = others
    }
}

/// What this computer and the ones ready to work with it add up to, and
/// each of them with what it is doing.
public struct Together: Equatable, Sendable {
    public struct Machine: Equatable, Sendable, Identifiable {
        /// "" for this computer, as jobs say it.
        public var id: String
        public var name: String
        /// Its own name, which says what sort of computer it is.
        public var kind: String
        public var isThis: Bool
        public var here: Bool
        public var cores: Int
        public var gpuCores: Int
        public var memoryGB: Double
        /// The graphics card or chip, and its own memory if it has some.
        public var graphics: String
        public var graphicsGB: Int
        public var freeDiskGB: Double
        public var state: String
        /// Pieces of jobs it is running, and questions it is answering.
        public var pieces = 0
        public var answering = false
        /// Its place in the model the computers run together, the part of it
        /// this one holds (0 when not known), and whether that is loaded.
        public var part: Int?
        public var holdsGB = 0.0
        public var loaded = false
        /// While it is asleep: whether it can be woken from here, and whether
        /// that was tried and didn't work.
        public var canWake = false
        public var didntWake = false
        public var working: Bool { pieces > 0 || answering }

        /// "Running 4 pieces", "Answering", or its state.
        public var doing: String {
            if pieces > 0 { return "Running \(pieces) \(pieces == 1 ? "piece" : "pieces")" }
            if part != nil {
                if !loaded { return "Loading its part" }
                return holdsGB > 0 ? "Holds \(Together.size(holdsGB))" : answering ? "Answering" : "Holds a part"
            }
            return answering ? "Answering" : state
        }
    }

    public var machines: [Machine]
    /// The model they run together, if there is one.
    public var split: PoolState.Split?

    public init(_ pool: PoolState, jobs: [Job] = [], thisName: String = "This Mac") {
        var pieces: [String: Int] = [:]
        for j in jobs where j.running { for p in j.places { pieces[p.id, default: 0] += p.running } }
        let me = pool.selfComputer
        machines = [Machine(id: "", name: thisName, kind: me.name, isThis: true, here: true, cores: me.cores, gpuCores: me.gpuCores, memoryGB: me.memoryGB,
                            graphics: me.graphics, graphicsGB: me.graphicsGB, freeDiskGB: me.freeDiskGB, state: "Ready", pieces: pieces[""] ?? 0)]
        for m in pool.members {
            let s = m.status, here = s.map { !$0.away } ?? false
            machines.append(Machine(id: m.id, name: m.name, kind: m.name, isThis: false, here: here, cores: s?.cores ?? 0, gpuCores: s?.gpuCores ?? 0,
                                    memoryGB: s?.memoryGB ?? 0, graphics: s?.graphics ?? "", graphicsGB: s?.graphicsGB ?? 0,
                                    freeDiskGB: s?.freeDiskGB ?? 0,
                                    state: s?.stateText ?? "Connecting", pieces: here ? pieces[m.id] ?? 0 : 0,
                                    answering: here && (s?.busy ?? 0) > 0,
                                    canWake: !here && s?.canWake == true && s?.waking != "waking", didntWake: !here && s?.waking == "failed"))
        }
        split = pool.split
        for (n, p) in (split?.parts ?? []).enumerated() {
            guard let i = machines.firstIndex(where: { $0.id == p.id && $0.here }) else { continue }
            machines[i].part = n; machines[i].holdsGB = p.gb; machines[i].loaded = split!.ready
            machines[i].answering = machines[i].answering || split!.busy
        }
    }

    private var here: [Machine] { machines.filter(\.here) }
    public var computers: Int { machines.count }
    public var ready: Int { here.count }
    public var cores: Int { here.reduce(0) { $0 + $1.cores } }
    public var gpuCores: Int { here.reduce(0) { $0 + $1.gpuCores } }
    public var memoryGB: Double { here.reduce(0) { $0 + $1.memoryGB } }
    public var graphicsGB: Int { here.reduce(0) { $0 + $1.graphicsGB } }

    public var freeDiskGB: Double { here.reduce(0) { $0 + $1.freeDiskGB } }

    /// "410 GB" or "1.2 TB".
    public static func space(_ gb: Double) -> String {
        gb < 1000 ? "\(Int(gb.rounded())) GB" : String(format: gb < 10_000 ? "%.1f TB" : "%.0f TB", gb / 1000)
    }

    /// "8 GB", or "3.4 GB" when small.
    public static func size(_ gb: Double) -> String { gb < 9.95 ? String(format: "%.1f GB", gb) : "\(Int(gb.rounded())) GB" }

    /// "142 GB, split between 4 computers".
    public var splitText: String {
        guard let split else { return "" }
        let gb = split.parts.reduce(0) { $0 + $1.gb }, among = "split between \(split.parts.count) computers"
        return gb > 0 ? "\(Self.size(gb)), \(among)" : among.prefix(1).uppercased() + among.dropFirst()
    }

    /// "3 computers, working as one".
    public var title: String {
        computers == 1 ? "This Mac" : ready == computers ? "\(computers) computers, working as one" : "\(ready) of \(computers) computers here now"
    }

    /// "22 cores · 56 GB of memory".
    public var detail: String {
        var parts: [String] = []
        if cores > 0 { parts.append("\(cores) cores") }
        if memoryGB >= 1 { parts.append("\(Int(memoryGB.rounded())) GB of memory") }
        return parts.joined(separator: " · ")
    }
}

/// How far back the Activity page looks.
public enum Stretch: String, Sendable, CaseIterable, Identifiable {
    case today, week, month, all
    public var id: String { rawValue }
    public var title: String {
        switch self {
        case .today: "Today"
        case .week: "7 Days"
        case .month: "30 Days"
        case .all: "All Time"
        }
    }
}

/// The history for one stretch of time.
public struct ActivityHistory: Decodable, Sendable, Equatable {
    /// An hour, a day or a month.
    public struct Bar: Decodable, Sendable, Equatable, Identifiable {
        public let at: Date
        public let answers: Int
        public let jobs: Int
        public let uses: Int
        public var id: Date { at }
        public init(at: Date, answers: Int, jobs: Int = 0, uses: Int = 0) { self.at = at; self.answers = answers; self.jobs = jobs; self.uses = uses }
    }
    /// Every app with something in this stretch.
    public let apps: [String]
    public let answers: [AppActivity]
    public let jobs: [Job]
    public let bars: [Bar]
    public let total: Int
    public let jobCount: Int
    /// Apps opened on another computer, apps added to one, and storage opened.
    public let uses: [AppUse]
    public let useCount: Int

    public init(apps: [String], answers: [AppActivity], jobs: [Job], bars: [Bar], total: Int, jobCount: Int, uses: [AppUse] = [], useCount: Int = 0) {
        self.uses = uses; self.useCount = useCount
        self.apps = apps; self.answers = answers; self.jobs = jobs; self.bars = bars; self.total = total; self.jobCount = jobCount
    }
    enum CodingKeys: String, CodingKey { case apps, answers, jobs, bars, total, uses, jobCount = "job_count", useCount = "use_count" }
}

/// One time the person used another computer.
public struct AppUse: Decodable, Sendable, Equatable, Identifiable {
    public enum Kind: String, Codable, Sendable { case app, added, storage }
    public let id: Int
    public let kind: Kind
    /// "" for storage.
    public let app: String
    public let computer: String
    public let began: Date
    /// When it was closed, if that is known.
    public let ended: Date?
    public init(id: Int, kind: Kind, app: String, computer: String, began: Date, ended: Date? = nil) {
        self.id = id; self.kind = kind; self.app = app; self.computer = computer; self.began = began; self.ended = ended
    }
}

/// An app's answers in that time, and who gave them.
public struct AppActivity: Decodable, Sendable, Equatable, Identifiable {
    public struct Place: Decodable, Sendable, Equatable {
        public let name: String
        public let done: Int
        public init(name: String, done: Int) { self.name = name; self.done = done }
    }
    public let app: String
    public let at: Date
    public let `where`: [Place]
    public var id: String { app }
    public init(app: String, at: Date, where places: [Place]) { self.app = app; self.at = at; self.where = places }

    public var answers: Int { `where`.reduce(0) { $0 + $1.done } }
    /// The same parts a job has, so both are drawn alike.
    public var places: [Job.Place] {
        `where`.map { Job.Place(id: $0.name == "This computer" ? "" : $0.name, name: $0.name, running: 0, done: $0.done) }
    }
}

/// A question an app asked lately. Only ever in the gateway's memory.
public struct RecentRequest: Decodable, Sendable, Equatable, Identifiable {
    public let id: Int
    public let app: String
    public let at: Date
    public let model: String
    public let question: String
    public let by: String
    /// How often it was asked in a row, as coding tools do for each step.
    public let times: Int
    /// True for a phone's question, whose words are not shown.
    public let hidden: Bool

    public init(id: Int, app: String, at: Date, model: String, question: String, by: String, times: Int = 1, hidden: Bool = false) {
        self.id = id; self.app = app; self.at = at; self.model = model
        self.question = question; self.by = by; self.times = times; self.hidden = hidden
    }

    enum CodingKeys: String, CodingKey { case id, app, at, model, question, by, times, hidden }
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(Int.self, forKey: .id)
        app = try c.decode(String.self, forKey: .app)
        at = try c.decode(Date.self, forKey: .at)
        model = try c.decode(String.self, forKey: .model)
        question = try c.decode(String.self, forKey: .question)
        by = try c.decode(String.self, forKey: .by)
        times = try c.decodeIfPresent(Int.self, forKey: .times) ?? 1
        hidden = try c.decodeIfPresent(Bool.self, forKey: .hidden) ?? false
    }
}

/// A job given to this computer: a program run once for each input, spread
/// across the person's computers.
public struct Job: Decodable, Sendable, Equatable, Identifiable {
    public let id: String
    /// The app that gave it, by its grant; nil for this computer's own person.
    public let owner: String?
    /// That app's name, in the history.
    public let app: String?
    public let name: String
    /// "running", "done", "failed" or "stopped".
    public let state: String
    public let createdAt: Date
    public let pieces: Int
    public let done: Int
    public let failed: Int
    public let secondsLeft: Int?
    public let computers: [String]?
    /// What each computer has done and is doing.
    public let places: [Place]

    public struct Place: Decodable, Sendable, Equatable, Identifiable {
        /// "" for this computer.
        public let id: String
        public let name: String
        public let running: Int
        public let done: Int
        public init(id: String, name: String, running: Int, done: Int) {
            self.id = id; self.name = name; self.running = running; self.done = done
        }
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        owner = try c.decodeIfPresent(String.self, forKey: .owner)
        app = try c.decodeIfPresent(String.self, forKey: .app)
        name = try c.decode(String.self, forKey: .name)
        state = try c.decode(String.self, forKey: .state)
        createdAt = try c.decode(Date.self, forKey: .createdAt)
        pieces = try c.decode(Int.self, forKey: .pieces)
        done = try c.decode(Int.self, forKey: .done)
        failed = try c.decode(Int.self, forKey: .failed)
        secondsLeft = try c.decodeIfPresent(Int.self, forKey: .secondsLeft)
        computers = try c.decodeIfPresent([String].self, forKey: .computers)
        places = try c.decodeIfPresent([Place].self, forKey: .places) ?? []
    }

    public init(id: String, owner: String? = nil, app: String? = nil, name: String, state: String, createdAt: Date = Date(), pieces: Int, done: Int, failed: Int = 0,
                secondsLeft: Int? = nil, computers: [String]? = nil, places: [Place] = []) {
        self.places = places; self.owner = owner; self.app = app
        self.id = id; self.name = name; self.state = state; self.createdAt = createdAt; self.pieces = pieces
        self.done = done; self.failed = failed; self.secondsLeft = secondsLeft; self.computers = computers
    }

    enum CodingKeys: String, CodingKey {
        case id, owner, app, name, state, pieces, done, failed, computers, places = "where", createdAt = "created_at", secondsLeft = "seconds_left"
    }

    public var running: Bool { state == "running" }
    public var share: Double { pieces == 0 ? 0 : Double(done + failed) / Double(pieces) }

    /// "42 of 120 · about 3 min left", for beside the computers it runs on.
    public var progressText: String {
        Job(id: id, name: name, state: state, createdAt: createdAt, pieces: pieces, done: done, failed: failed, secondsLeft: secondsLeft).detail
    }

    /// "42 of 120 · about 3 minutes left · on Mac mini and Studio PC".
    public var detail: String {
        var parts: [String] = []
        switch state {
        case "done": parts.append(pieces == 1 ? "Done" : "Done, all \(pieces)")
        case "failed": parts.append(pieces == 1 ? "Didn't finish" : "\(done) of \(pieces) finished, \(failed) didn't")
        case "stopped": parts.append(pieces == 0 ? "Stopped" : "Stopped after \(done) of \(pieces)")
        default:
            parts.append(pieces <= 1 ? "Running" : "\(done) of \(pieces)")
            if let s = secondsLeft { parts.append(s < 60 ? "under a minute left" : "about \((s + 30) / 60) min left") }
        }
        if let c = computers, !c.isEmpty { parts.append("on " + c.formatted(.list(type: .and))) }
        return parts.joined(separator: " · ")
    }
}

extension AdminClient {
    /// Looks around the network; takes about two seconds.
    public func around() async throws -> Around {
        try JSONDecoder().decode(Around.self, from: await poolCall("GET", "/admin/pool/around", timeout: 15))
    }

    /// Says whether other computers on the network can find this one.
    public func setFindable(_ on: Bool) async throws {
        _ = try await poolCall("PUT", "/admin/pool/findable", body: ["on": on])
    }

    /// The history for a stretch, for one app or (nil) all of them.
    public func activity(_ stretch: Stretch, app: String?) async throws -> ActivityHistory {
        var u = URLComponents()
        u.queryItems = [.init(name: "range", value: stretch.rawValue), .init(name: "app", value: app ?? "")]
        let query = (u.percentEncodedQuery ?? "").replacingOccurrences(of: "+", with: "%2B")
        return try gatewayDecoder().decode(ActivityHistory.self, from: await call("GET", "/admin/activity?" + query))
    }

    public func clearActivity() async throws { _ = try await call("DELETE", "/admin/activity") }

    /// Adds to the history that another computer was used, and returns its ID.
    @discardableResult
    public func used(_ kind: AppUse.Kind, app: String = "", on computer: String) async throws -> Int {
        struct Made: Decodable { let id: Int }
        return try JSONDecoder().decode(Made.self, from: await call("POST", "/admin/uses", json: ["kind": kind.rawValue, "app": app, "computer": computer])).id
    }
    public func useEnded(_ id: Int) async throws { _ = try await call("POST", "/admin/uses/\(id)/end") }

    /// The jobs given to this computer, newest first.
    public func jobs() async throws -> [Job] {
        try gatewayDecoder().decode([Job].self, from: await call("GET", "/admin/v1/jobs"))
    }

    /// What apps asked lately, newest first.
    public func requests() async throws -> [RecentRequest] {
        try gatewayDecoder().decode([RecentRequest].self, from: await call("GET", "/admin/requests"))
    }

    /// Runs one of the jobs that come with Trace Engine on whichever
    /// computers are free, once for each input, and returns its id.
    public func startJob(_ program: String, name: String, inputs: [Data]) async throws -> String {
        struct Made: Decodable { let id: String }
        let id = try JSONDecoder().decode(Made.self, from: await call("POST", "/admin/v1/jobs", json: ["program": program, "name": name])).id
        for (i, d) in inputs.enumerated() {
            var req = try request("POST", "/admin/v1/jobs/\(id)/pieces?name=\(i + 1).txt")
            req.httpBody = d
            let (body, resp) = try await session.data(for: req)
            let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else { throw GatewayError.refused(code, errorMessage(body)) }
        }
        _ = try await call("POST", "/admin/v1/jobs/\(id)/close")
        return id
    }

    public func job(_ id: String) async throws -> Job {
        try gatewayDecoder().decode(Job.self, from: await call("GET", "/admin/v1/jobs/\(id)"))
    }

    public func stopJob(_ id: String) async throws { _ = try await call("DELETE", "/admin/v1/jobs/\(id)") }
}
