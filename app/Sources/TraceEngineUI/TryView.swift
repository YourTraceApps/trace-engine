import SwiftUI
import TraceEngineCore

/// Try It: ask the model in use one question, to see it working before any
/// app connects. Same window on Windows and Linux.
public struct TryView: View {
    /// The model in use, or nil when there isn't one ready.
    let model: String?
    /// Why the model can't answer, if it can't.
    let problem: String?
    let ask: @MainActor (String) async throws -> AdminClient.Answer
    let openModels: () -> Void

    @State private var prompt = ""
    @State private var asking = false
    @State private var answer: AdminClient.Answer?
    @State private var failure: String?
    @FocusState private var focused: Bool

    public init(model: String?, problem: String?,
                answer: AdminClient.Answer? = nil,
                ask: @escaping @MainActor (String) async throws -> AdminClient.Answer,
                openModels: @escaping () -> Void) {
        self.model = model
        self.problem = problem
        self.ask = ask
        self.openModels = openModels
        _answer = State(initialValue: answer)
    }

    private var ready: Bool { model != nil && problem == nil }

    public var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            header
            Form {
                Section {
                    TextField("Question", text: $prompt,
                              prompt: Text("What's the capital of Portugal?"), axis: .vertical)
                        .lineLimit(3...6)
                        .labelsHidden()
                        .focused($focused)
                        .disabled(!ready || asking)
                        .onSubmit(send)
                }
                Section("Answer") {
                    answerView
                        .frame(maxWidth: .infinity, minHeight: 90, alignment: .topLeading)
                }
            }
            .formStyle(.grouped)
            .scrollContentBackground(.hidden)
            .padding(.horizontal, -20)

            HStack {
                if let answer {
                    Text("Answered by \(answer.model) on this Mac.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Button("Ask", action: send)
                    .keyboardShortcut(.return, modifiers: .command)
                    .buttonStyle(.borderedProminent)
                    .disabled(!ready || asking || prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(20)
        .frame(width: 480)
        .frame(minHeight: 420)
        .task {
            // Wait a beat so the window is key, then put the cursor in the box.
            try? await Task.sleep(for: .milliseconds(150))
            focused = ready
        }
        .onChange(of: ready) { _, now in if now { focused = true } }
    }

    private var header: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: "text.bubble")
                .font(.system(size: 22))
                .foregroundStyle(Color.accentColor)
                .frame(width: 32)
            VStack(alignment: .leading, spacing: 3) {
                if let model, ready {
                    Text("Ask \(model) anything.").font(.system(size: 13, weight: .semibold))
                    Text("It's your smallest model, so it answers quickly. It runs on this Mac, and nothing you type leaves it.")
                        .font(.system(size: 12)).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    Text(problem ?? "Set up a model first.")
                        .font(.system(size: 12)).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                    Button("Open Models…", action: openModels)
                        .buttonStyle(.link)
                        .font(.system(size: 12))
                }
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
