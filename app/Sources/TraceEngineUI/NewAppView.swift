import AppKit
import SwiftUI
import TraceEngineCore

/// Connects an app that has no Connect Trace button. The person names it,
/// then copies the address and key into it. The key is shown this once.
public struct NewAppView: View {
    let add: (String) async throws -> NewApp
    let done: () -> Void
    @State private var name = ""
    @State private var made: NewApp?
    @State private var problem: String?
    @State private var busy = false
    @State private var copied: String?

    public init(made: NewApp? = nil, add: @escaping (String) async throws -> NewApp, done: @escaping () -> Void) {
        self.add = add
        self.done = done
        _made = State(initialValue: made)
    }

    private var typed: String { name.trimmingCharacters(in: .whitespacesAndNewlines) }

    public var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if let made { keys(made) } else { ask }
        }
        .padding(20)
        .frame(width: 440)
        // Closing now would lose a key that is already made.
        .interactiveDismissDisabled(busy)
    }

    @ViewBuilder private var ask: some View {
        Text("Connect Another App").font(.headline)
        Text("Give it the app's name, so you know which one it is.").foregroundStyle(.secondary)
        TextField("App name", text: $name, prompt: Text("App name, for example DeepChat"))
            .textFieldStyle(.roundedBorder).labelsHidden().onSubmit(make)
        if let problem { Text(problem).font(.callout).foregroundStyle(.red).fixedSize(horizontal: false, vertical: true) }
        HStack {
            Spacer()
            Button("Cancel", role: .cancel, action: done).keyboardShortcut(.cancelAction).disabled(busy)
            Button("Continue", action: make).keyboardShortcut(.defaultAction).disabled(typed.isEmpty || busy)
        }
    }

    @ViewBuilder private func keys(_ app: NewApp) -> some View {
        Text("Paste These Into \(app.appName)").font(.headline)
        field("Address", app.address + "/v1")
        field("Key", app.key)
        Text("Choose “OpenAI compatible” in the app. If it adds /v1 to the address itself, leave that part off. The key is shown only now.")
            .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        HStack {
            Spacer()
            Button("Done", action: done).keyboardShortcut(.defaultAction)
        }
    }

    private func field(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(label).font(.callout.weight(.medium))
            HStack {
                Text(value).font(.callout.monospaced()).lineLimit(1).truncationMode(.middle).textSelection(.enabled)
                    .padding(.horizontal, 8).padding(.vertical, 5)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 6))
                Button(copied == label ? "Copied" : "Copy") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(value, forType: .string)
                    copied = label
                }
                .accessibilityLabel("Copy \(label.lowercased())")
            }
        }
    }

    private func make() {
        guard !typed.isEmpty, !busy else { return }
        busy = true
        problem = nil
        Task {
            do { made = try await add(typed) } catch GatewayError.refused(_, let message) { problem = message } catch {
                problem = "Trace Engine isn't answering. Turn it on, then try again."
            }
            busy = false
        }
    }
}
