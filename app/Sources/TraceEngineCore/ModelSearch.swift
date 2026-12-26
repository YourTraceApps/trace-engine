import Foundation

/// What the person wants a model for. Each maps to a Hugging Face search.
public enum UseCase: String, CaseIterable, Identifiable, Sendable {
    case chat = "Everyday chat"
    case coding = "Coding"
    case reasoning = "Reasoning"
    case vision = "Images"

    public var id: String { rawValue }

    /// What to search Hugging Face for.
    public var searchWords: String { query }

    var query: String {
        switch self {
        case .chat: "instruct"
        case .coding: "coder"
        case .reasoning: "thinking"
        case .vision: "vl"
        }
    }

    /// Trace's own picks (models.Choices) that suit this use, best first.
    public var picks: [String] {
        switch self {
        case .chat: ["gemma4:12b", "qwen3.5:4b", "qwen3.8:27b"]
        case .coding: ["qwen3.8:27b", "gpt-oss:20b"]
        case .reasoning: ["gpt-oss:20b", "qwen3.8:27b"]
        case .vision: ["qwen3.8:27b", "gemma4:12b"]
        }
    }

    /// Words in a model's name that mean it's for another use.
    var excludes: [String] {
        switch self {
        case .chat: ["coder", "-vl", "vision", "embed", "reranker"]
        case .coding, .reasoning: ["-vl", "vision", "embed", "reranker"]
        case .vision: ["coder", "embed", "reranker"]
        }
    }

    /// Whether a model found in a search suits this use.
    public func suits(_ m: FoundModel) -> Bool {
        let n = m.repo.lowercased()
        return !excludes.contains(where: n.contains)
    }

    public var blurb: String {
        switch self {
        case .chat: "Questions, drafting and summaries."
        case .coding: "Writing and explaining code."
        case .reasoning: "Step-by-step thinking. Takes its time on hard questions."
        case .vision: "Reads pictures as well as text."
        }
    }
}

/// A GGUF model found on Hugging Face.
public struct FoundModel: Identifiable, Sendable, Equatable {
    public let repo: String          // "unsloth/Qwen2.5-Coder-7B-Instruct-GGUF"
    public let downloads: Int
    public let paramsB: Double       // billions of parameters, 0 if unknown
    public let trusted: Bool

    public var id: String { repo }
    public var publisher: String { String(repo.split(separator: "/").first ?? "") }
    /// The repo name without the publisher or "-GGUF".
    public var title: String {
        var t = String(repo.split(separator: "/").last ?? Substring(repo))
        for suffix in ["-GGUF", "_GGUF", "-gguf"] where t.hasSuffix(suffix) { t = String(t.dropLast(suffix.count)) }
        return t.replacingOccurrences(of: "_", with: " ")
    }

    /// The name for people: "Qwen3 4B" from "Qwen3-4B-Instruct-2507".
    public var plainTitle: String {
        let drop: Set<String> = ["instruct", "it", "chat", "gguf", "hf"]
        let words = title.split(whereSeparator: { $0 == "-" || $0 == " " }).filter { w in
            let l = w.lowercased()
            if drop.contains(l) { return false }
            if l.count == 4, l.allSatisfy(\.isNumber) { return false }   // a date such as 2507
            return true
        }
        return words.joined(separator: " ")
    }
    /// Roughly what it needs on disk and in memory at the usual 4-bit size.
    public var approxGB: Double { paramsB * 0.6 }
    /// What Ollama is asked to download. Ollama picks a sensible size.
    public var pullName: String { "hf.co/" + repo }

    public func fits(memoryGB: Int) -> Bool {
        paramsB > 0 && approxGB + 3 <= Double(memoryGB) * 0.75
    }
}

/// Searches Hugging Face for GGUF models. This is the only part of Trace
/// Engine that reaches the internet on its own, and it sends only the
/// search words.
public struct ModelSearch: Sendable {
    /// Publishers whose GGUF conversions are widely used and reliable.
    public static let trustedPublishers = ["unsloth", "bartowski", "lmstudio-community", "ggml-org"]
    static let skipWords = ["abliterated", "uncensored", "heretic", "nsfw", "erotic", "jailbreak"]

    let session: URLSession
    public init(session: URLSession = .shared) { self.session = session }

    /// Models for a use case or free text, best first: trusted publishers
    /// only unless `everyone` is set, remixes skipped, sizes that fit this
    /// Mac first.
    public func search(_ text: String, memoryGB: Int, everyone: Bool = false) async throws -> [FoundModel] {
        let authors: [String?] = everyone ? [nil] : Self.trustedPublishers
        var all: [FoundModel] = []
        try await withThrowingTaskGroup(of: [FoundModel].self) { group in
            for author in authors {
                group.addTask { try await fetch(text, author: author, limit: everyone ? 40 : 12) }
            }
            for try await batch in group { all += batch }
        }
        // One entry per model: keep the most downloaded conversion.
        var best: [String: FoundModel] = [:]
        for m in all {
            let key = m.title.lowercased()
            if let have = best[key], have.downloads >= m.downloads { continue }
            best[key] = m
        }
        return best.values.sorted {
            let a = $0.fits(memoryGB: memoryGB), b = $1.fits(memoryGB: memoryGB)
            return a != b ? a : $0.downloads > $1.downloads
        }
    }

    /// Trending first, so newer models lead; all-time downloads if that
    /// sort isn't answered.
    private func fetch(_ text: String, author: String?, limit: Int) async throws -> [FoundModel] {
        let trending = try await fetch(text, author: author, limit: limit, sort: "trendingScore")
        return trending.isEmpty ? try await fetch(text, author: author, limit: limit, sort: "downloads") : trending
    }

    private func fetch(_ text: String, author: String?, limit: Int, sort: String) async throws -> [FoundModel] {
        var c = URLComponents(string: "https://huggingface.co/api/models")!
        c.queryItems = [
            URLQueryItem(name: "search", value: text),
            URLQueryItem(name: "filter", value: "gguf"),
            URLQueryItem(name: "sort", value: sort),
            URLQueryItem(name: "direction", value: "-1"),
            URLQueryItem(name: "limit", value: String(limit)),
            URLQueryItem(name: "expand[]", value: "gguf"),
            URLQueryItem(name: "expand[]", value: "downloads"),
        ]
        if let author { c.queryItems?.append(URLQueryItem(name: "author", value: author)) }
        var req = URLRequest(url: c.url!)
        req.timeoutInterval = 15
        req.setValue("TraceEngine", forHTTPHeaderField: "User-Agent")
        let (data, resp) = try await session.data(for: req)
        guard (resp as? HTTPURLResponse)?.statusCode == 200 else { return [] }
        struct Row: Decodable {
            let id: String
            let downloads: Int?
            let gguf: G?
            struct G: Decodable { let total: Double?; let architecture: String? }
        }
        let rows = (try? JSONDecoder().decode([Row].self, from: data)) ?? []
        return rows.compactMap { r in
            let lower = r.id.lowercased()
            if Self.skipWords.contains(where: lower.contains) { return nil }
            if r.gguf?.architecture == "clip" { return nil } // a vision add-on file, not a model
            let author = String(r.id.split(separator: "/").first ?? "")
            return FoundModel(repo: r.id, downloads: r.downloads ?? 0, paramsB: (r.gguf?.total ?? 0) / 1e9,
                              trusted: Self.trustedPublishers.contains(author))
        }
    }

    /// Turns what someone pastes into a name Ollama can download, or nil.
    /// Accepts Hugging Face and Ollama links, hf.co/… names and plain names.
    public static func modelName(fromLink input: String) -> String? {
        var s = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty else { return nil }
        for prefix in ["https://", "http://"] where s.lowercased().hasPrefix(prefix) { s = String(s.dropFirst(prefix.count)) }
        if s.hasPrefix("www.") { s = String(s.dropFirst(4)) }
        if s.hasSuffix("/") { s = String(s.dropLast()) }
        let lower = s.lowercased()
        if lower.hasPrefix("huggingface.co/") || lower.hasPrefix("hf.co/") {
            let path = s.split(separator: "/", omittingEmptySubsequences: true).dropFirst()
            guard path.count >= 2 else { return nil }
            let tag = path.count >= 2 ? String(path[path.startIndex + 1]) : ""
            return "hf.co/\(path[path.startIndex])/\(tag)"
        }
        if lower.hasPrefix("ollama.com/") {
            var path = Array(s.split(separator: "/").dropFirst().map(String.init))
            if path.first == "library" { path.removeFirst() }
            guard let first = path.first else { return nil }
            return path.count >= 2 && first != "library" ? "\(first)/\(path[1])" : first
        }
        guard s.range(of: #"^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$"#, options: .regularExpression) != nil else { return nil }
        return s
    }
}
