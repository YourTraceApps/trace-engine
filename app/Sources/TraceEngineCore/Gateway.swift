import CoreImage
import CoreImage.CIFilterBuiltins
import Foundation
import ImageIO

/// Names that must match `internal/brand` in the gateway.
public enum Brand {
    public static let name = "Trace Engine"
    public static let dirName = "TraceEngine"
}

/// Where the gateway keeps its state.
public struct StateFolder: Sendable {
    public let url: URL

    public init(url: URL) { self.url = url }

    /// TRACE_ENGINE_STATE points at another one, for development.
    public static var standard: StateFolder {
        if let path = ProcessInfo.processInfo.environment["TRACE_ENGINE_STATE"] { return StateFolder(url: URL(fileURLWithPath: path, isDirectory: true)) }
        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        return StateFolder(url: base.appendingPathComponent(Brand.dirName, isDirectory: true))
    }

    public struct RunFile: Decodable, Sendable, Equatable {
        public let port: Int
        public let pid: Int32
        public let version: String
    }

    /// The running gateway's `gateway.json`, if there is one.
    public func runFile() -> RunFile? {
        guard let data = try? Data(contentsOf: url.appendingPathComponent("gateway.json")) else { return nil }
        return try? JSONDecoder().decode(RunFile.self, from: data)
    }

    /// The running gateway's admin secret, if there is one.
    public func adminSecret() -> String? {
        guard let data = try? Data(contentsOf: url.appendingPathComponent("admin.secret")) else { return nil }
        let s = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        return s.isEmpty ? nil : s
    }

    /// True when gateway.json names a gateway that is still running. After a
    /// power cut the file is still there and another program may have its
    /// process number, so the gateway's port has to answer too.
    public func gatewayRunning() -> Bool {
        guard let rf = runFile(), rf.pid > 0, let port = UInt16(exactly: rf.port) else { return false }
        guard kill(rf.pid, 0) == 0 || errno == EPERM else { return false }
        let s = socket(AF_INET, SOCK_STREAM, 0)
        guard s >= 0 else { return false }
        defer { close(s) }
        var to = sockaddr_in()
        to.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        to.sin_family = sa_family_t(AF_INET)
        to.sin_port = port.bigEndian
        to.sin_addr.s_addr = inet_addr("127.0.0.1")
        return withUnsafePointer(to: &to) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(s, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) == 0 }
        }
    }
}

// MARK: - What the admin routes return

public struct OllamaState: Decodable, Sendable, Equatable {
    public let ok: Bool
    public let code: String?
    public let message: String?
}

public struct Status: Decodable, Sendable, Equatable {
    public let ollama: OllamaState
    public let models: [String]
    public let defaultModel: String?
    /// The model in use for apps: an online one ("cloud/…") if picked.
    public let chosenModel: String?

    enum CodingKeys: String, CodingKey { case ollama, models, defaultModel = "default_model", chosenModel = "chosen_model" }
}

/// An installed model, as the menu lists it.
public struct InstalledModel: Decodable, Sendable, Equatable, Identifiable {
    public let name: String
    public let sizeBytes: Int64
    public let isDefault: Bool
    /// How much it can take in at once. Nil if the gateway doesn't say.
    public let room: Room?
    public var id: String { name }

    public struct Room: Decodable, Sendable, Equatable {
        public struct Option: Decodable, Sendable, Equatable, Identifiable {
            public let tokens: Int
            /// False when it probably won't fit in this Mac's memory.
            public let fits: Bool
            public var id: Int { tokens }
            public init(tokens: Int, fits: Bool) { self.tokens = tokens; self.fits = fits }
        }
        public let tokens: Int
        public let automatic: Int
        /// The person's choice, 0 for Automatic.
        public let chosen: Int
        public let options: [Option]
        public init(tokens: Int, automatic: Int, chosen: Int, options: [Option]) {
            self.tokens = tokens; self.automatic = automatic; self.chosen = chosen; self.options = options
        }
        /// "32,768 tokens".
        public static func text(_ tokens: Int) -> String {
            "\(tokens.formatted(.number.locale(Locale(identifier: "en_GB")))) tokens"
        }
        /// "Automatic (32,768 tokens)".
        public var automaticText: String { "Automatic (\(Self.text(chosen == 0 ? tokens : automatic)))" }
    }

    public init(name: String, sizeBytes: Int64, isDefault: Bool, room: Room? = nil) {
        self.name = name
        self.sizeBytes = sizeBytes
        self.isDefault = isDefault
        self.room = room
    }

    enum CodingKeys: String, CodingKey { case name, sizeBytes = "size_bytes", isDefault = "default", room }

    /// "13 GB", "2.0 GB".
    public var sizeText: String {
        let gb = Double(sizeBytes) / 1_000_000_000
        return gb >= 10 ? "\(Int(gb.rounded())) GB" : String(format: "%.1f GB", gb)
    }
}

public struct PendingRequest: Decodable, Sendable, Equatable, Identifiable {
    public let userCode: String
    public let appName: String
    public let expiresAt: Date
    /// An app of this name is already connected; approving replaces it.
    public let replaces: Bool
    public var id: String { userCode }

    public init(userCode: String, appName: String, expiresAt: Date, replaces: Bool) {
        self.userCode = userCode
        self.appName = appName
        self.expiresAt = expiresAt
        self.replaces = replaces
    }

    enum CodingKeys: String, CodingKey {
        case userCode = "user_code", appName = "app_name", expiresAt = "expires_at", replaces
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        userCode = try c.decode(String.self, forKey: .userCode)
        appName = try c.decode(String.self, forKey: .appName)
        expiresAt = try c.decode(Date.self, forKey: .expiresAt)
        replaces = try c.decodeIfPresent(Bool.self, forKey: .replaces) ?? false
    }
}

/// An app connected by hand. The key is given once and can't be read again.
public struct NewApp: Decodable, Sendable, Equatable {
    public let appName: String
    public let address: String
    public let key: String

    public init(appName: String, address: String, key: String) {
        self.appName = appName
        self.address = address
        self.key = key
    }

    enum CodingKeys: String, CodingKey { case appName = "app_name", address, key }
}

public struct ConnectedApp: Decodable, Sendable, Equatable, Identifiable {
    public struct Usage: Decodable, Sendable, Equatable {
        public let requests: Int
        public let promptTokens: Int
        public let completionTokens: Int
        public init(requests: Int, promptTokens: Int, completionTokens: Int) {
            self.requests = requests
            self.promptTokens = promptTokens
            self.completionTokens = completionTokens
        }

        enum CodingKeys: String, CodingKey {
            case requests, promptTokens = "prompt_tokens", completionTokens = "completion_tokens"
        }
    }

    public init(id: String, appName: String, createdAt: Date, lastUsedAt: Date?, revoked: Bool, usage: Usage) {
        self.id = id
        self.appName = appName
        self.createdAt = createdAt
        self.lastUsedAt = lastUsedAt
        self.revoked = revoked
        self.usage = usage
    }

    public let id: String
    public let appName: String
    public let createdAt: Date
    public let lastUsedAt: Date?
    public let revoked: Bool
    public let usage: Usage

    enum CodingKeys: String, CodingKey {
        case id, appName = "app_name", createdAt = "created_at", lastUsedAt = "last_used_at", revoked, usage
    }
}

/// Decodes Go's RFC 3339 times, with or without fractional seconds.
public func gatewayDecoder() -> JSONDecoder {
    let d = JSONDecoder()
    d.dateDecodingStrategy = .custom { decoder in
        let s = try decoder.singleValueContainer().decode(String.self)
        let withFraction = ISO8601DateFormatter()
        withFraction.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = withFraction.date(from: s) { return date }
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        if let date = plain.date(from: s) { return date }
        throw DecodingError.dataCorruptedError(in: try decoder.singleValueContainer(),
                                               debugDescription: "Not an RFC 3339 time: \(s)")
    }
    return d
}

/// Where a model would run and how fast it would answer.
public struct ModelWhere: Decodable, Sendable, Equatable, Identifiable {
    public enum Place: Sendable, Equatable {
        case here, member, together
        /// Nowhere that can run it, or a place this build does not know.
        case nowhere
    }

    public let name: String
    public let `where`: Place
    public let member: String
    public let wordsPerSecond: Int
    public let beta: Bool
    public var id: String { name }

    public init(name: String, where place: Place, member: String = "", wordsPerSecond: Int = 0, beta: Bool = false) {
        self.name = name
        self.where = place
        self.member = member
        self.wordsPerSecond = wordsPerSecond
        self.beta = beta
    }

    enum CodingKeys: String, CodingKey {
        case name, `where`, member, wordsPerSecond = "words_per_second", beta
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        switch try c.decodeIfPresent(String.self, forKey: .where) {
        case "here": `where` = .here
        case "member": `where` = .member
        case "together": `where` = .together
        default: `where` = .nowhere
        }
        member = try c.decodeIfPresent(String.self, forKey: .member) ?? ""
        wordsPerSecond = try c.decodeIfPresent(Int.self, forKey: .wordsPerSecond) ?? 0
        beta = try c.decodeIfPresent(Bool.self, forKey: .beta) ?? false
    }

    /// "Runs on this Mac", or nil when there is nothing to say.
    public var runsText: String? {
        switch `where` {
        case .here: "Runs on this Mac"
        case .member: member.isEmpty ? nil : "Runs on \(member)"
        case .together: "Runs on your computers together"
        case .nowhere: nil
        }
    }

    /// "about 9 words a second", or nil when there is no estimate.
    public var speedText: String? {
        runsText == nil || wordsPerSecond < 1 ? nil : wordsPerSecond == 1 ? "about 1 word a second" : "about \(wordsPerSecond) words a second"
    }
}

public struct ModelChoice: Decodable, Sendable, Equatable, Identifiable {
    public let name: String
    public let tier: String
    public let sizeGB: Double
    public let minMemoryGB: Int
    public let note: String
    public var id: String { name }

    public init(name: String, tier: String, sizeGB: Double, minMemoryGB: Int, note: String) {
        self.name = name
        self.tier = tier
        self.sizeGB = sizeGB
        self.minMemoryGB = minMemoryGB
        self.note = note
    }

    enum CodingKeys: String, CodingKey {
        case name, tier, note, sizeGB = "size_gb", minMemoryGB = "min_memory_gb"
    }
}

public struct SystemInfo: Decodable, Sendable, Equatable {
    public struct Mac: Decodable, Sendable, Equatable {
        public let chip: String
        public let memoryGB: Int
        public init(chip: String, memoryGB: Int) { self.chip = chip; self.memoryGB = memoryGB }
        enum CodingKeys: String, CodingKey { case chip, memoryGB = "memory_gb" }
    }

    public let system: Mac
    public let choices: [ModelChoice]
    public let recommended: ModelChoice?

    public init(system: Mac, choices: [ModelChoice], recommended: ModelChoice?) {
        self.system = system
        self.choices = choices
        self.recommended = recommended
    }
}

/// One line of a model download's progress.
public struct PullEvent: Decodable, Sendable, Equatable {
    public let status: String?
    public let percent: Double?
    public let done: Bool?
    public let error: String?
}

/// Trace Engine's own copy of Ollama, installed from inside the app.
public struct EngineState: Decodable, Sendable, Equatable {
    public let installed: Bool
    public let running: Bool
    public let active: Bool
    public let stage: String?
    public let percent: Double
    public let error: String?
    public let downloadMB: Int

    public init(installed: Bool = false, running: Bool = false, active: Bool = false, stage: String? = nil,
                percent: Double = 0, error: String? = nil, downloadMB: Int = 0) {
        self.installed = installed; self.running = running; self.active = active
        self.stage = stage; self.percent = percent; self.error = error; self.downloadMB = downloadMB
    }

    enum CodingKeys: String, CodingKey {
        case installed, running, active, stage, percent, error, downloadMB = "download_mb"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        installed = try c.decodeIfPresent(Bool.self, forKey: .installed) ?? false
        running = try c.decodeIfPresent(Bool.self, forKey: .running) ?? false
        active = try c.decodeIfPresent(Bool.self, forKey: .active) ?? false
        stage = try c.decodeIfPresent(String.self, forKey: .stage)
        percent = try c.decodeIfPresent(Double.self, forKey: .percent) ?? 0
        error = try c.decodeIfPresent(String.self, forKey: .error)
        downloadMB = try c.decodeIfPresent(Int.self, forKey: .downloadMB) ?? 0
    }

    /// "190 MB", "1.7 GB".
    public var sizeText: String {
        downloadMB >= 1000 ? String(format: "%.1f GB", Double(downloadMB) / 1000) : "\(downloadMB) MB"
    }

    public var stageText: String {
        switch stage {
        case "downloading": "Downloading"
        case "checking": "Checking it's genuine"
        case "unpacking": "Unpacking"
        default: "Starting"
        }
    }
}

// MARK: - Your computers

/// What GET /admin/pool returns: this computer, the others working with it,
/// and the state of the join window.
public struct PoolState: Decodable, Sendable, Equatable {
    public struct Computer: Decodable, Sendable, Equatable, Identifiable {
        public let id: String
        public let name: String
        /// What this computer brings, in words; nil from an older gateway.
        public let hardware: String?
        public let memoryGB: Double
        public let cores: Int
        /// The graphics card or chip, its own memory and its cores, where known.
        public let graphics: String
        public let graphicsGB: Int
        public let gpuCores: Int
        /// Free storage; 0 from an older build.
        public let freeDiskGB: Double
        public init(id: String, name: String, hardware: String? = nil, memoryGB: Double = 0, cores: Int = 0,
                    graphics: String = "", graphicsGB: Int = 0, gpuCores: Int = 0, freeDiskGB: Double = 0) {
            self.freeDiskGB = freeDiskGB
            self.graphics = graphics; self.graphicsGB = graphicsGB; self.gpuCores = gpuCores
            self.id = id; self.name = name; self.hardware = hardware; self.memoryGB = memoryGB; self.cores = cores
        }
        enum CodingKeys: String, CodingKey {
            case id, name, hardware, cores, graphics, memoryGB = "memory_gb", graphicsGB = "graphics_gb", gpuCores = "gpu_cores", freeDiskGB = "free_disk_gb"
        }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            id = try c.decode(String.self, forKey: .id)
            name = try c.decode(String.self, forKey: .name)
            hardware = try c.decodeIfPresent(String.self, forKey: .hardware)
            memoryGB = try c.decodeIfPresent(Double.self, forKey: .memoryGB) ?? 0
            cores = try c.decodeIfPresent(Int.self, forKey: .cores) ?? 0
            graphics = try c.decodeIfPresent(String.self, forKey: .graphics) ?? ""
            graphicsGB = try c.decodeIfPresent(Int.self, forKey: .graphicsGB) ?? 0
            gpuCores = try c.decodeIfPresent(Int.self, forKey: .gpuCores) ?? 0
            freeDiskGB = try c.decodeIfPresent(Double.self, forKey: .freeDiskGB) ?? 0
        }
    }

    /// What a computer last said about itself; nil until it has.
    public struct Status: Decodable, Sendable, Equatable {
        public let away: Bool
        /// While away: whether this computer knows how to wake it, and how that
        /// is going ("", "waking" or "failed").
        public var canWake = false
        public var waking = ""
        /// Its Trace Engine next to this one: "older", "newer" or "".
        public var version = ""
        public let busy: Int
        public let models: [String]
        public let memoryGB: Double
        /// Processor cores; 0 from an older build.
        public let cores: Int
        public let gpu: Bool
        public let graphics: String
        public let graphicsGB: Int
        public let gpuCores: Int
        /// Free storage; 0 from an older build.
        public let freeDiskGB: Double
        /// What the computer brings, in words: "32 GB of memory · Apple M4".
        public let hardware: String
        /// Why the computer isn't taking work, as the gateway's code
        /// ("in_use", "on_battery", "paused", "off"); "" while it is.
        public let why: String
        /// Whether the computer is taking work; nil from a gateway that
        /// doesn't say (taken as sharing).
        public let sharing: Bool?
        /// The model the computer is downloading in the background.
        public let fetching: Fetching?
        public struct Fetching: Decodable, Sendable, Equatable {
            public let model: String
            public let percent: Double
            public init(model: String, percent: Double) { self.model = model; self.percent = percent }
        }
        public init(away: Bool, busy: Int, models: [String] = [], memoryGB: Double = 0, gpu: Bool = false,
                    why: String = "", sharing: Bool? = nil, fetching: Fetching? = nil, hardware: String = "", cores: Int = 0,
                    graphics: String = "", graphicsGB: Int = 0, gpuCores: Int = 0, freeDiskGB: Double = 0) {
            self.freeDiskGB = freeDiskGB
            self.cores = cores
            self.graphics = graphics; self.graphicsGB = graphicsGB; self.gpuCores = gpuCores
            self.away = away; self.busy = busy; self.models = models; self.memoryGB = memoryGB; self.gpu = gpu
            self.why = why; self.sharing = sharing; self.fetching = fetching; self.hardware = hardware
        }
        enum CodingKeys: String, CodingKey { 
            case canWake = "can_wake", waking, version
            case away, busy, models, gpu, why, sharing, fetching, hardware, cores, graphics, memoryGB = "memory_gb",
                 graphicsGB = "graphics_gb", gpuCores = "gpu_cores", freeDiskGB = "free_disk_gb"
        }

        /// Why its models can't answer now, and what changes that; "" while
        /// they can.
        public var waitingText: String {
            switch why {
            case "in_use": return "Someone is using it, so it helps once they stop. To let it help any time, turn off “Only when I'm not using it” there, in Settings › Computers."
            case "on_battery": return "It helps once it's plugged in."
            case "paused": return "Sharing is paused on it."
            case "off": return "To use this, turn on sharing there, in Settings › Computers."
            default: return sharing == false ? "It isn't sharing right now." : ""
            }
        }

        /// What the Computers tab says next to the computer: its reason
        /// when it has a known one, else Ready (Answering while busy) if
        /// it is taking work, and the download while it fetches. A
        /// computer that isn't taking work for a reason we don't know
        /// is never called Ready.
        public var stateText: String {
            if away { return waking == "waking" ? "Waking up…" : waking == "failed" ? "Didn't wake" : "Away" }
            var text: String
            switch why {
            case "in_use": text = "In use"
            case "on_battery": text = "On battery"
            case "paused": text = "Paused"
            case "off": text = "Sharing off"
            case "rules_not_read": text = "Starting"
            default:
                if sharing == false { text = "Not sharing right now" }
                else { text = busy > 0 ? "Ready · Answering" : "Ready" }
            }
            if let f = fetching { text += " · Downloading · \(Int(f.percent.rounded()))%" }
            return text
        }

        /// Any part may be missing or null; the rest still reads.
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            away = try c.decodeIfPresent(Bool.self, forKey: .away) ?? false
            canWake = try c.decodeIfPresent(Bool.self, forKey: .canWake) ?? false
            waking = try c.decodeIfPresent(String.self, forKey: .waking) ?? ""
            version = try c.decodeIfPresent(String.self, forKey: .version) ?? ""
            busy = try c.decodeIfPresent(Int.self, forKey: .busy) ?? 0
            models = try c.decodeIfPresent([String].self, forKey: .models) ?? []
            memoryGB = try c.decodeIfPresent(Double.self, forKey: .memoryGB) ?? 0
            gpu = try c.decodeIfPresent(Bool.self, forKey: .gpu) ?? false
            graphics = try c.decodeIfPresent(String.self, forKey: .graphics) ?? ""
            graphicsGB = try c.decodeIfPresent(Int.self, forKey: .graphicsGB) ?? 0
            gpuCores = try c.decodeIfPresent(Int.self, forKey: .gpuCores) ?? 0
            freeDiskGB = try c.decodeIfPresent(Double.self, forKey: .freeDiskGB) ?? 0
            cores = try c.decodeIfPresent(Int.self, forKey: .cores) ?? 0
            hardware = try c.decodeIfPresent(String.self, forKey: .hardware) ?? ""
            why = try c.decodeIfPresent(String.self, forKey: .why) ?? ""
            sharing = try c.decodeIfPresent(Bool.self, forKey: .sharing)
            fetching = try? c.decodeIfPresent(Fetching.self, forKey: .fetching)
        }
    }

    /// This computer's own sharing rules.
    public struct Rules: Decodable, Sendable, Equatable {
        public let share: Bool
        public let onlyIdle: Bool
        public let notOnBattery: Bool
        public let maxMemoryPct: Int
        public let pausedUntil: Date?
        public let stayAwake: Bool
        public let combine: Bool
        public let autoWake: Bool
        public init(share: Bool = true, onlyIdle: Bool = false, notOnBattery: Bool = true,
                    maxMemoryPct: Int = 75, pausedUntil: Date? = nil, stayAwake: Bool = true, combine: Bool = false, autoWake: Bool = true) {
            self.stayAwake = stayAwake; self.combine = combine; self.autoWake = autoWake
            self.share = share; self.onlyIdle = onlyIdle; self.notOnBattery = notOnBattery
            self.maxMemoryPct = maxMemoryPct; self.pausedUntil = pausedUntil
        }
        enum CodingKeys: String, CodingKey {
            case share, onlyIdle = "only_idle", notOnBattery = "not_on_battery",
                 maxMemoryPct = "max_memory_pct", pausedUntil = "paused_until", stayAwake = "stay_awake", combine, autoWake = "auto_wake"
        }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            share = try c.decodeIfPresent(Bool.self, forKey: .share) ?? true
            onlyIdle = try c.decodeIfPresent(Bool.self, forKey: .onlyIdle) ?? false
            notOnBattery = try c.decodeIfPresent(Bool.self, forKey: .notOnBattery) ?? true
            maxMemoryPct = try c.decodeIfPresent(Int.self, forKey: .maxMemoryPct) ?? 75
            pausedUntil = try c.decodeIfPresent(Date.self, forKey: .pausedUntil)
            stayAwake = try c.decodeIfPresent(Bool.self, forKey: .stayAwake) ?? true
            combine = try c.decodeIfPresent(Bool.self, forKey: .combine) ?? false
            autoWake = try c.decodeIfPresent(Bool.self, forKey: .autoWake) ?? true
        }
    }

    /// Whether this computer is taking work now, and if not, why:
    /// "off", "paused", "in_use" or "on_battery".
    public struct SharingNow: Decodable, Sendable, Equatable {
        public let ok: Bool
        public let why: String
        public init(ok: Bool = true, why: String = "") { self.ok = ok; self.why = why }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            ok = try c.decodeIfPresent(Bool.self, forKey: .ok) ?? true
            why = try c.decodeIfPresent(String.self, forKey: .why) ?? ""
        }
        enum CodingKeys: String, CodingKey { case ok, why }
    }

    public struct Member: Decodable, Sendable, Equatable, Identifiable {
        public let id: String
        public let name: String
        public let addedAt: Date?
        public let status: Status?
        public init(id: String, name: String, addedAt: Date? = nil, status: Status? = nil) {
            self.id = id; self.name = name; self.addedAt = addedAt; self.status = status
        }
        enum CodingKeys: String, CodingKey { case id, name, status, addedAt = "added_at" }
    }

    /// Which computer answered last; `by` is the person's own name for it.
    public struct Answer: Decodable, Sendable, Equatable {
        public let by: String
        public let at: Date?
        public init(by: String, at: Date? = nil) { self.by = by; self.at = at }
        enum CodingKeys: String, CodingKey { case by, at }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            by = try c.decodeIfPresent(String.self, forKey: .by) ?? ""
            at = try c.decodeIfPresent(Date.self, forKey: .at)
        }
    }

    /// The model asked for wasn't available, so another one answers.
    public struct Fallback: Decodable, Sendable, Equatable {
        public let asked: String
        public let using: String
        /// "combine" when the model chosen needs more of the person's
        /// computers than are helping now; empty when it is away.
        public let why: String
        public init(asked: String, using: String, why: String = "") {
            self.asked = asked; self.using = using; self.why = why
        }
        enum CodingKeys: String, CodingKey { case asked, using, why }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            asked = try c.decodeIfPresent(String.self, forKey: .asked) ?? ""
            using = try c.decodeIfPresent(String.self, forKey: .using) ?? ""
            why = try c.decodeIfPresent(String.self, forKey: .why) ?? ""
        }
    }

    public struct Join: Decodable, Sendable, Equatable {
        public let open: Bool
        public let code: String
        public let fromName: String
        public let joined: Bool
        public let confirmed: Bool
        public let until: Date?
        /// True while the wait is for one computer that is confirmed
        /// without a code; error is a code for such a wait that ended
        /// unjoined.
        public let expected: Bool
        public let error: String
        /// True when another computer opened it by asking to connect.
        public let asked: Bool

        public init(open: Bool = false, code: String = "", fromName: String = "", joined: Bool = false,
                    confirmed: Bool = false, until: Date? = nil, expected: Bool = false, error: String = "", asked: Bool = false) {
            self.asked = asked
            self.open = open; self.code = code; self.fromName = fromName
            self.joined = joined; self.confirmed = confirmed; self.until = until
            self.expected = expected; self.error = error
        }

        enum CodingKeys: String, CodingKey {
            case open, code, joined, confirmed, until, expected, error, asked, fromName = "from_name"
        }

        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            open = try c.decodeIfPresent(Bool.self, forKey: .open) ?? false
            code = try c.decodeIfPresent(String.self, forKey: .code) ?? ""
            fromName = try c.decodeIfPresent(String.self, forKey: .fromName) ?? ""
            joined = try c.decodeIfPresent(Bool.self, forKey: .joined) ?? false
            confirmed = try c.decodeIfPresent(Bool.self, forKey: .confirmed) ?? false
            until = try c.decodeIfPresent(Date.self, forKey: .until)
            expected = try c.decodeIfPresent(Bool.self, forKey: .expected) ?? false
            asked = try c.decodeIfPresent(Bool.self, forKey: .asked) ?? false
            error = try c.decodeIfPresent(String.self, forKey: .error) ?? ""
        }
    }

    /// A phone or laptop running Trace Chat that can ask the group.
    public struct Phone: Decodable, Sendable, Equatable, Identifiable {
        public let id: String
        public let name: String
        public let addedBy: String
        public let addedAt: Date?

        public init(id: String, name: String, addedBy: String = "", addedAt: Date? = nil) {
            self.id = id; self.name = name; self.addedBy = addedBy; self.addedAt = addedAt
        }

        enum CodingKeys: String, CodingKey { case id, name, addedBy = "added_by", addedAt = "added_at" }

        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            id = try c.decode(String.self, forKey: .id)
            name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
            addedBy = try c.decodeIfPresent(String.self, forKey: .addedBy) ?? ""
            addedAt = try c.decodeIfPresent(Date.self, forKey: .addedAt)
        }
    }

    /// The window for adding a phone. `url` is what the QR code holds; it is
    /// never shown as text. Once a phone has started, `phoneName` and `code`
    /// are set; `allowed` is true once this Mac's person allowed the code;
    /// `phoneID` is set once the phone has its key.
    public struct PhonePairing: Decodable, Sendable, Equatable {
        public let open: Bool
        public let url: String
        public let until: Date?
        public let phoneName: String
        public let code: String
        public let allowed: Bool
        public let phoneID: String

        public init(open: Bool = false, url: String = "", until: Date? = nil, phoneName: String = "",
                    code: String = "", allowed: Bool = false, phoneID: String = "") {
            self.open = open; self.url = url; self.until = until; self.phoneName = phoneName
            self.code = code; self.allowed = allowed; self.phoneID = phoneID
        }

        enum CodingKeys: String, CodingKey {
            case open, url, until, code, allowed
            case phoneName = "phone_name", phoneID = "phone_id"
        }

        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            open = try c.decodeIfPresent(Bool.self, forKey: .open) ?? false
            url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
            until = try c.decodeIfPresent(Date.self, forKey: .until)
            phoneName = try c.decodeIfPresent(String.self, forKey: .phoneName) ?? ""
            code = try c.decodeIfPresent(String.self, forKey: .code) ?? ""
            allowed = try c.decodeIfPresent(Bool.self, forKey: .allowed) ?? false
            phoneID = try c.decodeIfPresent(String.self, forKey: .phoneID) ?? ""
        }

        /// False when the link carries no address a phone could reach: this
        /// computer has no private network connection.
        public var hasAddress: Bool {
            guard let q = url.firstIndex(of: "?") else { return false }
            return url[url.index(after: q)...].split(separator: "&").contains { $0.hasPrefix("a=") }
        }
    }

    /// One AI model running on several computers together.
    public struct Split: Decodable, Sendable, Equatable {
        public struct Part: Decodable, Sendable, Equatable, Identifiable {
            /// "" for this computer.
            public let id: String
            /// How much of the model it holds; 0 when that isn't known.
            public let gb: Double
            public init(id: String, gb: Double) { self.id = id; self.gb = gb }
        }
        public let model: String
        public let ready: Bool
        public let busy: Bool
        public let parts: [Part]
        public init(model: String, ready: Bool = true, busy: Bool = false, parts: [Part]) {
            self.model = model; self.ready = ready; self.busy = busy; self.parts = parts
        }
    }

    /// The model running on this computer and others together, if one is.
    public var split: Split?
    public let selfComputer: Computer
    public let members: [Member]
    public let join: Join
    public let phones: [Phone]
    public let phonePairing: PhonePairing
    public let lastAnswer: Answer?
    public let fallback: Fallback?
    public let rules: Rules
    public let sharingNow: SharingNow
    /// True when this computer has a battery.
    public let laptop: Bool
    /// False when the system cannot say whether someone is using it.
    public let idleKnown: Bool
    /// Whether this computer runs jobs for the others.
    public let jobs: Bool
    /// Whether other computers on the network can find this one while the
    /// app is open.
    public let findable: Bool
    /// The gateway's whole answer, as it came: an edition built on this
    /// app reads the fields it added there (set by AdminClient.pool).
    public var reply: Data?

    public init(selfComputer: Computer, members: [Member], join: Join,
                phones: [Phone] = [], phonePairing: PhonePairing = PhonePairing(),
                lastAnswer: Answer? = nil, fallback: Fallback? = nil,
                rules: Rules = Rules(), sharingNow: SharingNow = SharingNow(),
                laptop: Bool = false, idleKnown: Bool = true, jobs: Bool = false, findable: Bool = true,
                reply: Data? = nil) {
        self.findable = findable
        self.selfComputer = selfComputer; self.members = members; self.join = join
        self.phones = phones; self.phonePairing = phonePairing
        self.lastAnswer = lastAnswer; self.fallback = fallback
        self.rules = rules; self.sharingNow = sharingNow; self.laptop = laptop; self.idleKnown = idleKnown
        self.jobs = jobs; self.reply = reply
    }

    enum CodingKeys: String, CodingKey {
        case selfComputer = "self", members, join, phones, fallback, rules, laptop, jobs, findable, split,
             phonePairing = "phone_pairing",
             lastAnswer = "last_answer", sharingNow = "sharing_now", idleKnown = "idle_known"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        selfComputer = try c.decode(Computer.self, forKey: .selfComputer)
        members = try c.decode([Member].self, forKey: .members)
        join = try c.decode(Join.self, forKey: .join)
        phones = try c.decodeIfPresent([Phone].self, forKey: .phones) ?? []
        phonePairing = try c.decodeIfPresent(PhonePairing.self, forKey: .phonePairing) ?? PhonePairing()
        lastAnswer = try c.decodeIfPresent(Answer.self, forKey: .lastAnswer)
        fallback = try c.decodeIfPresent(Fallback.self, forKey: .fallback)
        rules = try c.decodeIfPresent(Rules.self, forKey: .rules) ?? Rules()
        sharingNow = try c.decodeIfPresent(SharingNow.self, forKey: .sharingNow) ?? SharingNow()
        laptop = try c.decodeIfPresent(Bool.self, forKey: .laptop) ?? false
        idleKnown = try c.decodeIfPresent(Bool.self, forKey: .idleKnown) ?? true
        jobs = try c.decodeIfPresent(Bool.self, forKey: .jobs) ?? false
        findable = try c.decodeIfPresent(Bool.self, forKey: .findable) ?? false
        split = try? c.decodeIfPresent(Split.self, forKey: .split)
    }

    /// True while sharing is paused.
    public var paused: Bool { !sharingNow.ok && sharingNow.why == "paused" }

    /// The one line saying what this computer is doing for the others.
    public func sharingLine(timeStyle: (Date) -> String = { $0.formatted(date: .omitted, time: .shortened) }) -> String? {
        if sharingNow.ok { return "Sharing now" }
        switch sharingNow.why {
        case "in_use": return "Waiting until you're away"
        case "on_battery": return "Waiting for power"
        case "off": return "Sharing is off"
        case "rules_not_read": return "Starting"
        case "paused":
            if let until = rules.pausedUntil { return "Paused until \(timeStyle(until))" }
            return "Paused"
        default: return "Not sharing right now"
        }
    }

    /// "Last answer: …", naming this computer `thisComputer` ("This Mac"),
    /// or nil when there is nothing to say or this computer is on its own.
    public func lastAnswerLine(thisComputer: String) -> String? {
        guard !members.isEmpty, let by = lastAnswer?.by, !by.isEmpty else { return nil }
        // The gateway names this computer "This computer".
        return "Last answer: \(by == "This computer" ? thisComputer : by)"
    }

    /// The note shown while another model stands in for the one chosen, or
    /// nil when none does or this computer is on its own.
    public var fallbackNote: String? {
        guard !members.isEmpty, let f = fallback, !f.asked.isEmpty, !f.using.isEmpty else { return nil }
        if f.why == "combine" {
            return "\(f.asked) needs more of your computers right now, so answers use \(f.using)."
        }
        return "Answers use \(f.using) while \(f.asked) is away."
    }
}

/// A computer waiting to be added, found nearby.
public struct NearbyComputer: Decodable, Sendable, Equatable, Identifiable {
    public let id: String
    public let name: String
    public init(id: String, name: String) { self.id = id; self.name = name }
}

// MARK: - The admin client

/// The message in the gateway's error shape, {"error":{"message":…}}, or the
/// flat {"code","message"} the computer routes use, or the raw text.
public func errorMessage(_ data: Data) -> String {
    let text = String(decoding: data, as: UTF8.self)
    let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
    return (json?["error"] as? [String: Any])?["message"] as? String
        ?? json?["message"] as? String ?? text
}

public enum GatewayError: Error, Equatable {
    case notRunning
    /// The gateway took too long, usually because the other computer did.
    case unreachable
    case refused(Int, String)
}

/// Calls the running gateway's /admin routes with the secret from this launch.
public struct AdminClient: Sendable {
    public let folder: StateFolder
    public let session: URLSession

    public init(folder: StateFolder = .standard, session: URLSession = .shared) {
        self.folder = folder
        self.session = session
    }

    /// A request to the gateway's admin routes, with this launch's secret.
    /// Public, with call and poolCall, for an edition's own routes.
    public func request(_ method: String, _ path: String) throws -> URLRequest {
        guard let rf = folder.runFile(), let secret = folder.adminSecret() else { throw GatewayError.notRunning }
        var req = URLRequest(url: URL(string: "http://127.0.0.1:\(rf.port)\(path)")!)
        req.httpMethod = method
        req.timeoutInterval = 5
        req.setValue(secret, forHTTPHeaderField: "X-Admin-Secret")
        return req
    }

    public func call(_ method: String, _ path: String, json: [String: Any]? = nil, timeout: TimeInterval? = nil) async throws -> Data {
        var req = try request(method, path)
        if let timeout { req.timeoutInterval = timeout }
        if let json {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: json)
        }
        let data: Data, resp: URLResponse
        do {
            (data, resp) = try await session.data(for: req)
        } catch {
            throw GatewayError.notRunning
        }
        let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(code) else {
            throw GatewayError.refused(code, json == nil ? String(decoding: data, as: UTF8.self) : errorMessage(data))
        }
        return data
    }

    public func status() async throws -> Status {
        try gatewayDecoder().decode(Status.self, from: await call("GET", "/admin/status"))
    }

    public func pending() async throws -> [PendingRequest] {
        try gatewayDecoder().decode([PendingRequest].self, from: await call("GET", "/admin/pending"))
    }

    public func apps() async throws -> [ConnectedApp] {
        try gatewayDecoder().decode([ConnectedApp].self, from: await call("GET", "/admin/apps"))
    }

    public func system() async throws -> SystemInfo {
        try gatewayDecoder().decode(SystemInfo.self, from: await call("GET", "/admin/system"))
    }

    /// Downloads a model by name (Ollama's library, or hf.co/… from
    /// Hugging Face), yielding progress until done. Cancelling the task that
    /// iterates the stream cancels the download.
    public func pull(_ model: String) -> AsyncThrowingStream<PullEvent, Error> {
        stream("/admin/models/pull", ["model": model])
    }

    /// Adds a model from a .gguf file on this Mac, yielding progress.
    public func importModel(path: String, name: String) -> AsyncThrowingStream<PullEvent, Error> {
        stream("/admin/models/import", ["path": path, "model": name])
    }

    public func engine() async throws -> EngineState {
        try gatewayDecoder().decode(EngineState.self, from: await call("GET", "/admin/engine"))
    }

    public func installEngine() async throws { _ = try await call("POST", "/admin/engine/install") }

    /// Starts a model downloading in the gateway's background, or queues it
    /// until the AI engine is ready.
    public func backgroundDownload(_ model: String, makeDefault: Bool) async throws {
        var req = try request("POST", "/admin/downloads")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try JSONSerialization.data(withJSONObject: ["model": model, "make_default": makeDefault])
        let (data, resp) = try await session.data(for: req)
        let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(code) else { throw GatewayError.refused(code, String(decoding: data, as: UTF8.self)) }
    }

    /// One answer from the model in use, for Try It.
    public struct Answer: Decodable, Sendable, Equatable {
        public let model: String
        public let reply: String
        /// The computer that answered; nil or empty for this one.
        public let by: String?
        public init(model: String, reply: String, by: String? = nil) {
            self.model = model
            self.reply = reply
            self.by = by
        }
    }

    /// Asks the model in use one question. The first answer can take a while
    /// as the model loads, so this waits up to five minutes. Errors carry the
    /// gateway's own words, fit to show.
    public func ask(_ prompt: String) async throws -> Answer {
        var req = try request("POST", "/admin/try")
        req.timeoutInterval = 5 * 60
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try JSONSerialization.data(withJSONObject: ["prompt": prompt])
        let data: Data, resp: URLResponse
        do {
            (data, resp) = try await session.data(for: req)
        } catch {
            throw GatewayError.notRunning
        }
        let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(code) else {
            throw GatewayError.refused(code, errorMessage(data))
        }
        return try JSONDecoder().decode(Answer.self, from: data)
    }

    public func models() async throws -> [InstalledModel] {
        try gatewayDecoder().decode([InstalledModel].self, from: await call("GET", "/admin/models"))
    }

    /// Where each of these models would run, and how fast it would answer.
    public func modelsWhere(_ names: [String]) async throws -> [ModelWhere] {
        var comps = URLComponents()
        comps.queryItems = [URLQueryItem(name: "models", value: names.joined(separator: ","))]
        let query = comps.percentEncodedQuery ?? ""
        return try gatewayDecoder().decode([ModelWhere].self, from: await call("GET", "/admin/pool/where?" + query))
    }

    public func setDefaultModel(_ name: String) async throws {
        _ = try await call("POST", "/admin/default-model", json: ["model": name])
    }

    /// Chooses how much a model can take in at once, 0 for Automatic.
    public func setRoom(_ name: String, tokens: Int) async throws {
        _ = try await call("POST", "/admin/models/room", json: ["model": name, "tokens": tokens])
    }

    public func deleteModel(_ name: String) async throws {
        var req = try request("POST", "/admin/models/delete")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try JSONSerialization.data(withJSONObject: ["model": name])
        let (data, resp) = try await session.data(for: req)
        let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(code) else { throw GatewayError.refused(code, String(decoding: data, as: UTF8.self)) }
    }

    private func stream(_ path: String, _ body: [String: String]) -> AsyncThrowingStream<PullEvent, Error> {
        AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    var req = try request("POST", path)
                    req.timeoutInterval = 60 * 60 * 6
                    req.setValue("application/json", forHTTPHeaderField: "Content-Type")
                    req.httpBody = try JSONSerialization.data(withJSONObject: body)
                    let (bytes, resp) = try await session.bytes(for: req)
                    let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
                    guard (200..<300).contains(code) else {
                        var text = ""
                        for try await line in bytes.lines { text += line }
                        // The gateway's error shape: {"error":{"message":…}}
                        let msg = (try? JSONSerialization.jsonObject(with: Data(text.utf8)) as? [String: Any])
                            .flatMap { ($0["error"] as? [String: Any])?["message"] as? String } ?? text
                        throw GatewayError.refused(code, msg)
                    }
                    for try await line in bytes.lines {
                        guard let ev = try? JSONDecoder().decode(PullEvent.self, from: Data(line.utf8)) else { continue }
                        continuation.yield(ev)
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }

    // MARK: Your computers

    /// A call whose refusal carries the gateway's own words, fit to show.
    public func poolCall(_ method: String, _ path: String, body: [String: any Sendable]? = nil,
                          timeout: TimeInterval = 10) async throws -> Data {
        var req = try request(method, path)
        req.timeoutInterval = timeout
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let data: Data, resp: URLResponse
        do {
            (data, resp) = try await session.data(for: req)
        } catch {
            throw poolFailure(error)
        }
        let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(code) else { throw GatewayError.refused(code, errorMessage(data)) }
        return data
    }

    /// Asking as a screen keeps this computer findable: the gateway knows
    /// there is an app here to show another computer's request.
    public func pool() async throws -> PoolState {
        let data = try await poolCall("GET", "/admin/pool?screen=1", timeout: 5)
        var state = try gatewayDecoder().decode(PoolState.self, from: data)
        state.reply = data
        return state
    }

    /// This computer starts waiting to be added by another.
    public func openJoin() async throws { _ = try await poolCall("POST", "/admin/pool/join") }
    public func closeJoin() async throws { _ = try await poolCall("DELETE", "/admin/pool/join") }
    public func confirmJoin(code: String) async throws {
        _ = try await poolCall("POST", "/admin/pool/join/confirm", body: ["code": code])
    }
    public func rejectJoin() async throws { _ = try await poolCall("POST", "/admin/pool/join/reject") }

    public func nearby() async throws -> [NearbyComputer] {
        try JSONDecoder().decode([NearbyComputer].self, from: await poolCall("GET", "/admin/pool/nearby", timeout: 15))
    }

    /// Asks a nearby computer to pair; returns the code both should show.
    public func hello(_ id: String) async throws -> String {
        struct Reply: Decodable { let code: String }
        // The gateway looks for up to 2 s, gives the hello 10 s, then the
        // reveal 10 s more (22 s in all).
        let data = try await poolCall("POST", "/admin/pool/hello/\(id)", timeout: 25)
        return try JSONDecoder().decode(Reply.self, from: data).code
    }

    /// Adds the computer once it confirms the code. This waits up to about
    /// two minutes for the other computer.
    public func approveComputer(_ id: String) async throws {
        _ = try await poolCall("POST", "/admin/pool/approve/\(id)", timeout: 150)
    }

    /// Changes this computer's sharing rules; only what is given changes.
    public func setRules(share: Bool? = nil, onlyIdle: Bool? = nil, notOnBattery: Bool? = nil,
                         maxMemoryPct: Int? = nil, stayAwake: Bool? = nil, combine: Bool? = nil, autoWake: Bool? = nil) async throws {
        var body: [String: any Sendable] = [:]
        if let share { body["share"] = share }
        if let onlyIdle { body["only_idle"] = onlyIdle }
        if let notOnBattery { body["not_on_battery"] = notOnBattery }
        if let maxMemoryPct { body["max_memory_pct"] = maxMemoryPct }
        if let stayAwake { body["stay_awake"] = stayAwake }
        if let combine { body["combine"] = combine }
        if let autoWake { body["auto_wake"] = autoWake }
        _ = try await poolCall("PUT", "/admin/pool/rules", body: body)
    }

    /// Says whether this computer runs jobs for the others.
    public func setJobs(_ on: Bool) async throws {
        _ = try await poolCall("PUT", "/admin/pool/jobs", body: ["on": on])
    }

    /// Whether the person's other computers may use this one's apps.
    public func sharesApps() async throws -> Bool {
        struct On: Decodable { let on: Bool }
        return try JSONDecoder().decode(On.self, from: await poolCall("GET", "/admin/pool/windows")).on
    }
    public func setSharesApps(_ on: Bool) async throws { _ = try await poolCall("PUT", "/admin/pool/windows", body: ["on": on]) }

    /// Whether a connected app may run jobs.
    public func appMayRunJobs(_ id: String) async throws -> Bool {
        struct Out: Decodable { let allowed: Bool }
        return try JSONDecoder().decode(Out.self, from: await call("GET", "/admin/apps/\(id)/jobs")).allowed
    }

    public func setAppMayRunJobs(_ id: String, _ allowed: Bool) async throws {
        _ = try await call("POST", "/admin/apps/\(id)/jobs", json: ["allowed": allowed])
    }

    /// Stops this computer taking work for the others for an hour.
    public func pauseSharing() async throws { _ = try await poolCall("POST", "/admin/pool/pause") }
    public func resumeSharing() async throws { _ = try await poolCall("DELETE", "/admin/pool/pause") }

    /// Wakes a computer that is asleep.
    public func wakeComputer(_ id: String) async throws {
        _ = try await poolCall("POST", "/admin/pool/members/\(id)/wake")
    }

    public func removeComputer(_ id: String) async throws {
        _ = try await poolCall("DELETE", "/admin/pool/members/\(id)")
    }

    // MARK: Phones and laptops

    /// Opens the window for adding a phone and returns the link the QR code holds.
    @discardableResult
    public func openPhonePairing() async throws -> String {
        struct Reply: Decodable { let url: String }
        return try JSONDecoder().decode(Reply.self, from: await poolCall("POST", "/admin/phones/pair")).url
    }
    public func closePhonePairing() async throws { _ = try await poolCall("DELETE", "/admin/phones/pair") }
    /// Allows the code that was on screen, not whatever is current.
    public func allowPhone(code: String) async throws {
        _ = try await poolCall("POST", "/admin/phones/pair/allow", body: ["code": code])
    }
    public func rejectPhone() async throws { _ = try await poolCall("POST", "/admin/phones/pair/reject") }
    public func removePhone(_ id: String) async throws {
        _ = try await poolCall("DELETE", "/admin/phones/\(id)")
    }

    public func approve(_ code: String) async throws { _ = try await call("POST", "/admin/pending/\(code)/approve") }
    public func deny(_ code: String) async throws { _ = try await call("POST", "/admin/pending/\(code)/deny") }
    /// Makes a key for an app that has no Connect Trace button.
    public func addApp(named name: String) async throws -> NewApp {
        try gatewayDecoder().decode(NewApp.self, from: await call("POST", "/admin/apps", json: ["name": name]))
    }

    public func revoke(_ id: String) async throws { _ = try await call("POST", "/admin/apps/\(id)/revoke") }
}

/// Refuses every redirect: the answer that points elsewhere is the answer.
public final class NoRedirects: NSObject, URLSessionTaskDelegate, Sendable {
    public static let shared = NoRedirects()
    public func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest) async -> URLRequest? { nil }
}

/// What a failed pool call means: a timeout is the other computer being slow
/// to answer, a cancel is the person moving on, and only a refused
/// connection means the gateway isn't there.
public func poolFailure(_ error: Error) -> Error {
    guard let url = error as? URLError else { return GatewayError.notRunning }
    switch url.code {
    case .timedOut: return GatewayError.unreachable
    case .cancelled: return CancellationError()
    default: return GatewayError.notRunning
    }
}

/// "Used 2 minutes ago", "Not used yet".
public func usedText(_ date: Date?, now: Date = Date()) -> String {
    guard let date else { return "Not used yet" }
    if now.timeIntervalSince(date) < 60 { return "Used just now" }
    let f = RelativeDateTimeFormatter()
    f.unitsStyle = .full
    return "Used " + f.localizedString(for: date, relativeTo: now)
}

// MARK: - The pairing code for a phone

public enum PhoneQR {
    /// The link as a QR code at correction level M: black and white, one
    /// whole number of pixels per module (no smoothing), with a white border
    /// of four modules. Nil for an empty link.
    public static func image(for link: String, scale: Int = 8) -> CGImage? {
        guard !link.isEmpty else { return nil }
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(link.utf8)
        filter.correctionLevel = "M"
        guard let out = filter.outputImage else { return nil }
        let modules = Int(out.extent.width)
        guard modules > 0 else { return nil }
        let quiet = 4
        let side = (modules + 2 * quiet) * scale
        let context = CGContext(data: nil, width: side, height: side, bitsPerComponent: 8, bytesPerRow: 0,
                                space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue)
        guard let context, let small = CIContext(options: [.useSoftwareRenderer: true])
            .createCGImage(out, from: out.extent, format: .L8, colorSpace: CGColorSpaceCreateDeviceGray())
        else { return nil }
        context.setFillColor(gray: 1, alpha: 1)
        context.fill(CGRect(x: 0, y: 0, width: side, height: side))
        context.interpolationQuality = .none
        context.draw(small, in: CGRect(x: quiet * scale, y: quiet * scale, width: modules * scale, height: modules * scale))
        return context.makeImage()
    }
}
