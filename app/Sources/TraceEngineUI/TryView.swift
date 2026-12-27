import SwiftUI
import TraceEngineCore

/// Try It: a quick job that shows the person's computers working together,
/// and one question for an AI model, before any app connects.
public struct TryView: View {
    /// The model in use, or nil when there isn't one ready.
    let model: String?
    /// Why the model can't answer, if it can't.
    let problem: String?
    let ask: @MainActor (String) async throws -> AdminClient.Answer
    let openModels: () -> Void
    /// Runs the quick job, calling back as it goes.
    let runJob: @MainActor (@escaping @MainActor (Job) -> Void) async throws -> Void
    @State private var job: Job?
    @State private var jobRunning = false
    @State private var jobFailure: String?
    @State private var took: Double?

    @State private var prompt = ""
    @State private var asking = false
    @State private var answer: AdminClient.Answer?
    @State private var failure: String?
    @FocusState private var focused: Bool

    public init(model: String?, problem: String?,
                answer: AdminClient.Answer? = nil,
                ask: @escaping @MainActor (String) async throws -> AdminClient.Answer,
                openModels: @escaping () -> Void,
                job: Job? = nil, took: Double? = nil,
                runJob: @escaping @MainActor (@escaping @MainActor (Job) -> Void) async throws -> Void = { _ in }) {
        self.runJob = runJob
        _job = State(initialValue: job)
        _took = State(initialValue: took)
        self.model = model
        self.problem = problem
        self.ask = ask
        self.openModels = openModels
        _answer = State(initialValue: answer)
    }

    private var ready: Bool { model != nil && problem == nil }

    public var body: some View {
        Form {
            Section {
                HStack(spacing: 12) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Put your computers to work").font(.system(size: 13, weight: .semibold))
                        Text("Runs 60 small sums on whichever computers are free. It takes a few seconds.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                    Spacer()
                    if jobRunning { ProgressView().controlSize(.small) }
                    Button(job == nil ? "Start" : "Run Again", action: start).buttonStyle(.borderedProminent).disabled(jobRunning)
                }
                if let job {
                    JobPlaces(job: job)
                    if let took {
                        Text(String(format: "Finished in %.1f seconds on %d %@.", took, job.places.count, job.places.count == 1 ? "computer" : "computers"))
                            .font(.system(size: 12, weight: .medium))
                    }
                }
                if let jobFailure { Text(jobFailure).font(.caption).foregroundStyle(.orange) }
            } header: { Text("A quick job") }
            Section {
                if ready {
                    TextField("Question", text: $prompt, prompt: Text("What's the capital of Portugal?"), axis: .vertical)
                        .lineLimit(2...5).labelsHidden().focused($focused).disabled(asking).onSubmit(send)
                    if asking || failure != nil || answer != nil { answerView.frame(maxWidth: .infinity, alignment: .leading) }
                    HStack {
                        if let answer {
                            Text("Answered by \(answer.model) on \(answer.by.flatMap { $0.isEmpty ? nil : $0 } ?? "this Mac").").font(.caption).foregroundStyle(.secondary)
                        } else if let model {
                            Text("Asks \(model), your smallest model, on your own computers.").font(.caption).foregroundStyle(.secondary)
                        }
                        Spacer()
                        Button("Ask", action: send).keyboardShortcut(.return, modifiers: .command)
                            .disabled(asking || prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                } else {
                    HStack {
                        Text(problem ?? "Set up a model first.").foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                        Spacer()
                        Button("Open Models…", action: openModels)
                    }
                }
            } header: { Text("Ask an AI model") }
        }
        .formStyle(.grouped)
        .frame(width: 480)
        .frame(minHeight: 400)
    }

    private func start() {
        jobRunning = true; jobFailure = nil; job = nil; took = nil
        let from = Date()
        Task { @MainActor in
            defer { jobRunning = false }
            do {
                try await runJob { job = $0 }
                if job?.state == "done" { took = Date().timeIntervalSince(from) } else { jobFailure = "It didn't finish. Try again." }
            } catch GatewayError.refused(_, let message) {
                jobFailure = message.isEmpty ? "It didn't start. Try again." : message
            } catch {
                jobFailure = "Trace Engine isn't running. Turn it on from the menu bar."
            }
        }
    }

    @ViewBuilder private var answerView: some View {
        if asking {
            HStack(spacing: 8) {
                ProgressView().controlSize(.small)
                Text("Thinking… the first answer can take a while.").foregroundStyle(.secondary)
            }
        } else if let failure {
            SwiftUI.Label(failure, systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(.orange)
        } else if let answer {
            Text(answer.reply).textSelection(.enabled)
        } else {
            Text("The answer appears here.").foregroundStyle(.tertiary)
        }
    }

    private func send() {
        let q = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        guard ready, !asking, !q.isEmpty else { return }
        asking = true
        failure = nil
        answer = nil
        Task { @MainActor in
            defer { asking = false }
            do {
                answer = try await ask(q)
            } catch GatewayError.refused(_, let message) {
                failure = message.isEmpty ? "The model couldn't answer. Try again." : message
            } catch {
                failure = "Trace Engine isn't running. Turn it on from the menu bar."
            }
        }
    }
}
