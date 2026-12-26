import Foundation

/// A model too big for this Mac's memory that it can run with its storage's
/// help.
public struct BiggerModel: Decodable, Sendable, Equatable, Identifiable {
    public let name: String
    public let title: String
    public let sizeBytes: Int64
    public let wordsPerSecond: Int
    public let license: String
    /// Set when the licence should be read before business use.
    public let licenseUrl: String?
    public let installed: Bool
    public var id: String { name }

    public init(name: String, title: String, sizeBytes: Int64, wordsPerSecond: Int, license: String,
                licenseUrl: String? = nil, installed: Bool = false) {
        self.name = name; self.title = title; self.sizeBytes = sizeBytes; self.wordsPerSecond = wordsPerSecond
        self.license = license; self.licenseUrl = licenseUrl; self.installed = installed
    }

    enum CodingKeys: String, CodingKey {
        case name, title, license, installed
        case sizeBytes = "size_bytes", wordsPerSecond = "words_per_second", licenseUrl = "license_url"
    }

    public var speedText: String {
        let n = max(1, wordsPerSecond)
        return "about \(n) \(n == 1 ? "word" : "words") a second"
    }
    public var sizeText: String { "\(Int((Double(sizeBytes) / 1e9).rounded())) GB" }
    public var licensePage: URL? {
        licenseUrl.flatMap(URL.init(string:)).flatMap { $0.scheme == "https" ? $0 : nil }
    }
}

/// The Models page's bigger models. `ready` once this Mac has been checked;
/// `stage` is set while it is being checked.
public struct BiggerModels: Decodable, Sendable, Equatable {
    public var supported = false
    public var ready = false
    public var setupMB = 0
    public var stage: String?
    public var percent = 0.0
    public var error: String?
    public var models: [BiggerModel] = []
    public var downloading: String?
    public var downloadPercent = 0.0
    public var inUse = ""

    public init() {}

    enum CodingKeys: String, CodingKey {
        case supported, ready, stage, percent, error, models, downloading
        case setupMB = "setup_mb", downloadPercent = "download_percent", inUse = "in_use"
    }

    /// Something is running in the background.
    public var busy: Bool { !(stage ?? "").isEmpty || !(downloading ?? "").isEmpty }
}

extension AdminClient {
    /// What is offered, without starting anything.
    public func bigger() async throws -> BiggerModels {
        try JSONDecoder().decode(BiggerModels.self, from: await call("GET", "/admin/bigger"))
    }
    /// Finds the models that suit this Mac, in the background.
    public func checkBigger() async throws { _ = try await call("POST", "/admin/bigger/check", json: [:]) }
    /// Stops the check or download in progress.
    public func cancelBigger() async throws { _ = try await call("POST", "/admin/bigger/cancel", json: [:]) }
    /// Gets a model whose licence note the person has been shown.
    public func downloadBigger(_ name: String) async throws {
        _ = try await call("POST", "/admin/bigger/download", json: ["model": name, "license_read": true])
    }
    public func deleteBigger(_ name: String) async throws {
        _ = try await call("POST", "/admin/bigger/delete", json: ["model": name], timeout: 180)
    }
}
