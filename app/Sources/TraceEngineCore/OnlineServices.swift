import Foundation

/// The online services Trace Engine sets up without asking for an address.
/// Each speaks the OpenAI-compatible chat API at baseURL.
public struct OnlineService: Identifiable, Sendable, Equatable, Hashable {
    public let id: String
    public let name: String
    /// One line that tells someone who isn't technical which one this is.
    public let blurb: String
    public let baseURL: String
    public let keyPage: URL?
    /// Parts of model names to prefer, best first. The newest match wins.
    let prefer: [String]
    /// Answers through a tool signed in to the person's own plan (Claude
    /// Code, Codex): no address or key, and the tool's name for messages.
    public var tool: String? = nil
    public var isPlan: Bool { tool != nil }

    public static let claudePlan = OnlineService(
        id: "claude-code", name: "Claude plan", blurb: "Through Claude Code · no key",
        baseURL: "", keyPage: nil, prefer: ["sonnet"], tool: "Claude Code")
    public static let chatgptPlan = OnlineService(
        id: "codex", name: "ChatGPT plan", blurb: "Through Codex · no key",
        baseURL: "", keyPage: nil, prefer: ["default"], tool: "Codex")

    public static let openai = OnlineService(
        id: "openai", name: "OpenAI", blurb: "The makers of ChatGPT",
        baseURL: "https://api.openai.com/v1", keyPage: URL(string: "https://platform.openai.com/api-keys"),
        prefer: ["gpt-5", "gpt-4.1", "gpt-4o"])
    public static let anthropic = OnlineService(
        id: "anthropic", name: "Anthropic", blurb: "The makers of Claude",
        baseURL: "https://api.anthropic.com/v1", keyPage: URL(string: "https://console.anthropic.com/settings/keys"),
        prefer: ["claude-sonnet", "claude-opus"])
    public static let google = OnlineService(
        id: "google", name: "Google", blurb: "The makers of Gemini",
        baseURL: "https://generativelanguage.googleapis.com/v1beta/openai", keyPage: URL(string: "https://aistudio.google.com/apikey"),
        prefer: ["gemini-3-pro", "gemini-2.5-pro", "pro"])
    public static let openrouter = OnlineService(
        id: "openrouter", name: "OpenRouter", blurb: "Many services, one key",
        baseURL: "https://openrouter.ai/api/v1", keyPage: URL(string: "https://openrouter.ai/keys"),
        prefer: ["anthropic/claude-sonnet", "openai/gpt-5", "google/gemini"])

    /// Any other OpenAI-compatible service, at an address the person types.
    public static func other(baseURL: String) -> OnlineService {
        OnlineService(id: "other", name: "Other service", blurb: "", baseURL: baseURL, keyPage: nil, prefer: [])
    }

    public static let all: [OnlineService] = [.claudePlan, .chatgptPlan, .openai, .anthropic, .google, .openrouter]

    /// The saved service, by id; "other" keeps the saved address.
    public static func saved(id: String, baseURL: String) -> OnlineService? {
        all.first { $0.id == id } ?? (baseURL.isEmpty ? nil : .other(baseURL: baseURL))
    }

    /// An address the gateway takes: https, or this Mac itself.
    public static func goodAddress(_ s: String) -> Bool {
        guard let u = URL(string: s.trimmingCharacters(in: .whitespaces)), let host = u.host(), !host.isEmpty else { return false }
        return u.scheme == "https" || (u.scheme == "http" && ["localhost", "127.0.0.1"].contains(host))
    }

    /// The model to start with: for the first preferred name part that any
    /// model has, the newest such model (highest name); otherwise the first.
    public func recommend(_ models: [String]) -> String? {
        for part in prefer {
            let matches = models.filter { $0.lowercased().contains(part) && !$0.lowercased().contains("mini") && !$0.lowercased().contains("nano") }
            if let best = matches.max(by: { $0.localizedStandardCompare($1) == .orderedAscending }) { return best }
        }
        return models.first
    }
}

extension AdminClient {
    /// Asks the service for its models with key, which checks the key. An
    /// empty key uses the saved one. Errors carry words fit to show.
    public func checkOnline(provider: String = "", baseURL: String, key: String, account: String = "") async throws -> [String] {
        struct Out: Decodable { let models: [String] }
        let data = try await call("POST", "/admin/cloud/check", json: ["account": account, "provider": provider, "base_url": baseURL, "api_key": key])
        return try JSONDecoder().decode(Out.self, from: data).models
    }
}
