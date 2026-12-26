import Foundation
import Observation
import TraceEngineCore

/// The model download in progress, owned by the app rather than any window,
/// so it carries on when setup moves on or a window closes, and the menu can
/// always show it and cancel it. One download at a time.
@MainActor
@Observable
final class Downloads {
    struct Job: Equatable {
        let model: String
        var percent: Double
        var status: String
    }

    private(set) var job: Job?
    /// The last download's failure, shown until the next one starts.
    private(set) var failure: String?
    /// The last model that finished, for windows that want to react.
    private(set) var finished: String?

    @ObservationIgnored private let client: AdminClient
    @ObservationIgnored private var task: Task<Void, Never>?
    @ObservationIgnored var onFinish: (String) -> Void = { _ in }

    init(client: AdminClient) { self.client = client }

    private static let resumeKey = "unfinishedDownload"

    /// Picks up a download that was still running when Trace Engine last
    /// quit. Ollama keeps what it already fetched, so it carries on from there.
    func resumeUnfinished() {
        guard let saved = UserDefaults.standard.dictionary(forKey: Self.resumeKey),
              let model = saved["model"] as? String else { return }
        start(model, makeDefault: saved["makeDefault"] as? Bool ?? false)
    }

    private func remember(_ model: String?, makeDefault: Bool = false) {
        if let model {
            UserDefaults.standard.set(["model": model, "makeDefault": makeDefault], forKey: Self.resumeKey)
        } else {
            UserDefaults.standard.removeObject(forKey: Self.resumeKey)
        }
    }

    var isRunning: Bool { job != nil }

    /// Starts downloading model. With makeDefault, it becomes the default
    /// model when done (what someone picking a model in setup expects).
    func start(_ model: String, makeDefault: Bool) {
        guard job == nil else { return }
        failure = nil
        job = Job(model: model, percent: 0, status: "Starting")
        remember(model, makeDefault: makeDefault)
        task = Task { [weak self] in
            guard let self else { return }
            do {
                for try await ev in client.pull(model) {
                    if let err = ev.error { finish(failed: err); return }
                    if ev.done == true { break }
                    job = Job(model: model, percent: ev.percent ?? job?.percent ?? 0, status: Self.friendly(ev.status))
                }
                if makeDefault { try? await client.setDefaultModel(model) }
                remember(nil)
                job = nil
                finished = model
                onFinish(model)
            } catch {
                if Task.isCancelled { job = nil; return }
                if case GatewayError.refused(_, let msg) = error { finish(failed: msg) }
                else { finish(failed: "The download of \(model) stopped. Check the connection and try again.") }
            }
        }
    }

    private func finish(failed message: String) {
        remember(nil)
        job = nil
        failure = message
    }

    func cancel() {
        remember(nil)
        task?.cancel()
        task = nil
        job = nil
    }

    static func friendly(_ status: String?) -> String {
        switch status ?? "" {
        case "preparing": "Getting it ready"
        case let s where s.hasPrefix("pulling") && s != "pulling manifest": "Downloading"
        case let s where s.contains("verifying"): "Checking the download"
        case let s where s.contains("writing"): "Saving"
        default: "Starting"
        }
    }
}
