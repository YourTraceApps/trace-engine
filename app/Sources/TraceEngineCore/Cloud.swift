import Foundation

// MARK: - Online models: what the /admin/cloud routes return

/// One online service set up: a Claude or ChatGPT plan, or a service with a key.
public struct CloudAccount: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var provider: String
    /// "Claude plan", "OpenAI".
    public var name: String
    public var baseURL: String
    public var models: [String]
    public var hasKey: Bool

    public init(id: String, provider: String, name: String = "", baseURL: String = "", models: [String] = [], hasKey: Bool = false) {
        self.id = id; self.provider = provider; self.name = name; self.baseURL = baseURL; self.models = models; self.hasKey = hasKey
    }

    enum CodingKeys: String, CodingKey { case id, provider, name, baseURL = "base_url", models, hasKey = "has_key" }

    public var isPlan: Bool { provider == "claude-code" || provider == "codex" }
    public var usable: Bool { isPlan || (hasKey && !baseURL.isEmpty) }
}

/// The online settings, as the gateway shows them. Keys are never sent back.
public struct CloudSettings: Codable, Sendable, Equatable {
    public var enabled: Bool
    /// Questions go without the approval window (still scrubbed and logged).
    public var sendWithoutAsking: Bool
    public var accounts: [CloudAccount]

    public init(enabled: Bool = false, sendWithoutAsking: Bool = false, accounts: [CloudAccount] = []) {
        self.enabled = enabled
        self.sendWithoutAsking = sendWithoutAsking
        self.accounts = accounts
    }

    enum CodingKeys: String, CodingKey { case enabled, sendWithoutAsking = "send_without_asking", accounts }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? false
        sendWithoutAsking = try c.decodeIfPresent(Bool.self, forKey: .sendWithoutAsking) ?? false
        accounts = try c.decodeIfPresent([CloudAccount].self, forKey: .accounts) ?? []
    }

    /// At least one service is set up.
    public var connected: Bool { accounts.contains(where: \.usable) }
}

/// One detail swapped out of a question.
public struct CloudSwap: Decodable, Sendable, Equatable, Identifiable {
    public let placeholder: String
    public let kind: String
    public let original: String
    public var id: String { placeholder }

    public init(placeholder: String, kind: String, original: String) {
        self.placeholder = placeholder
        self.kind = kind
        self.original = original
    }

    /// "Name", "Email", for the swap list.
    public var kindText: String {
        switch kind {
        case "PERSON": "Name"
        case "ORG": "Organisation"
        case "ADDRESS": "Address"
        case "EMAIL": "Email"
        case "PHONE": "Phone"
        case "IBAN": "Bank account"
        case "CARD": "Card number"
        case "ID": "ID number"
        case "IP": "IP address"
        case "SECRET": "Password or key"
        default: "Detail"
        }
    }
}

/// A question waiting for the person to send it or not.
public struct CloudQuestion: Decodable, Sendable, Equatable, Identifiable {
    public struct Message: Decodable, Sendable, Equatable {
        public let role: String
        public let text: String
        public init(role: String, text: String) {
            self.role = role
            self.text = text
        }
    }

    public let id: String
    public let appName: String
    public let model: String
    public let messages: [Message]
    public let swaps: [CloudSwap]
    /// False when the local model could not look for names.
    public let namesChecked: Bool
    public let expiresAt: Date

    public init(id: String, appName: String, model: String, messages: [Message], swaps: [CloudSwap],
                namesChecked: Bool, expiresAt: Date) {
        self.id = id
        self.appName = appName
        self.model = model
        self.messages = messages
        self.swaps = swaps
        self.namesChecked = namesChecked
        self.expiresAt = expiresAt
    }

    enum CodingKeys: String, CodingKey {
        case id, appName = "app_name", model, messages, swaps, namesChecked = "names_checked", expiresAt = "expires_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        appName = try c.decode(String.self, forKey: .appName)
        model = try c.decode(String.self, forKey: .model)
        messages = try c.decodeIfPresent([Message].self, forKey: .messages) ?? []
        swaps = try c.decodeIfPresent([CloudSwap].self, forKey: .swaps) ?? []
        namesChecked = try c.decode(Bool.self, forKey: .namesChecked)
        expiresAt = try c.decode(Date.self, forKey: .expiresAt)
    }
}

/// One question that went out, from the log.
public struct CloudSent: Decodable, Sendable, Equatable, Identifiable {
    public let time: Date
    public let appName: String
    public let model: String
    public let swaps: [String: Int]
    public let status: Int
    public var id: Date { time }

    enum CodingKeys: String, CodingKey { case time, appName = "app_name", model, swaps, status }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        time = try c.decode(Date.self, forKey: .time)
        appName = try c.decode(String.self, forKey: .appName)
        model = try c.decode(String.self, forKey: .model)
        swaps = try c.decodeIfPresent([String: Int].self, forKey: .swaps) ?? [:]
        status = try c.decode(Int.self, forKey: .status)
    }

    /// "3 details swapped".
    public var swapText: String {
        let n = swaps.values.reduce(0, +)
        return n == 1 ? "1 detail swapped" : "\(n) details swapped"
    }
}

extension AdminClient {
    public func cloudSettings() async throws -> CloudSettings {
        try gatewayDecoder().decode(CloudSettings.self, from: await call("GET", "/admin/cloud"))
    }

    /// Saves the settings. A nil key leaves the saved key alone; "" clears it.
    @discardableResult
    /// Order lists account ids as the person wants them; add always makes
    /// another account, so one service can be there with two keys.
    public func saveCloud(enabled: Bool? = nil, add: Bool = false, name: String? = nil, order: [String]? = nil, provider: String? = nil, baseURL: String? = nil, models: [String]? = nil,
                          apiKey: String? = nil, sendWithoutAsking: Bool? = nil,
                          account: String? = nil, remove: String? = nil) async throws -> CloudSettings {
        var body: [String: Any] = [:]
        if add { body["new"] = true }
        if let name { body["name"] = name }
        if let order { body["order"] = order }
        if let account { body["account"] = account }
        if let remove { body["remove"] = remove }
        if let sendWithoutAsking { body["send_without_asking"] = sendWithoutAsking }
        if let provider { body["provider"] = provider }
        if let enabled { body["enabled"] = enabled }
        if let baseURL { body["base_url"] = baseURL }
        if let models { body["models"] = models }
        if let apiKey { body["api_key"] = apiKey }
        let data = try await call("POST", "/admin/cloud", json: body)
        return try gatewayDecoder().decode(CloudSettings.self, from: data)
    }

    public func cloudPending() async throws -> [CloudQuestion] {
        try gatewayDecoder().decode([CloudQuestion].self, from: await call("GET", "/admin/cloud/pending"))
    }

    public func cloudLog() async throws -> [CloudSent] {
        try gatewayDecoder().decode([CloudSent].self, from: await call("GET", "/admin/cloud/log"))
    }

    public func decideCloud(_ id: String, send: Bool) async throws {
        _ = try await call("POST", "/admin/cloud/pending/\(id)/\(send ? "send" : "deny")")
    }
}

/// One day's use by one app.
public struct DayUsage: Decodable, Sendable, Equatable, Identifiable {
    public let day: String
    public let requests: Int
    public let promptTokens: Int
    public let completionTokens: Int
    public var id: String { day }

    public init(day: String, requests: Int, promptTokens: Int = 0, completionTokens: Int = 0) {
        self.day = day; self.requests = requests; self.promptTokens = promptTokens; self.completionTokens = completionTokens
    }

    enum CodingKeys: String, CodingKey { case day, requests, promptTokens = "prompt_tokens", completionTokens = "completion_tokens" }

    /// The day as a date, for the chart.
    public var date: Date {
        let f = DateFormatter()
        f.dateFormat = "yyyy-MM-dd"
        return f.date(from: day) ?? Date()
    }
}

/// What an app may do with online models.
public enum OnlinePolicy: String, CaseIterable, Sendable, Identifiable {
    case usual = "", ask, allow, block
    public var id: String { rawValue }
    public var label: String {
        switch self {
        case .usual: "Like other apps"
        case .ask: "Ask each time"
        case .allow: "Allow without asking"
        case .block: "Don't allow"
        }
    }
}

extension AdminClient {
    public func appUsage(_ id: String) async throws -> [DayUsage] {
        try JSONDecoder().decode([DayUsage].self, from: await call("GET", "/admin/apps/\(id)/usage"))
    }

    public func appOnlinePolicy(_ id: String) async throws -> OnlinePolicy {
        struct Out: Decodable { let policy: String }
        let p = try JSONDecoder().decode(Out.self, from: await call("GET", "/admin/apps/\(id)/online")).policy
        return OnlinePolicy(rawValue: p) ?? .usual
    }

    public func setAppOnlinePolicy(_ id: String, _ policy: OnlinePolicy) async throws {
        _ = try await call("POST", "/admin/apps/\(id)/online", json: ["policy": policy.rawValue])
    }
}
