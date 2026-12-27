import SwiftUI
import TraceEngineCore

/// A pairing code, large enough to compare across a room.
public struct CodeBox: View {
    let code: String
    public init(_ code: String) { self.code = code }
    public var body: some View {
        Text(code)
            .font(.system(size: 28, weight: .semibold, design: .monospaced))
            .frame(maxWidth: .infinity)
            .padding(.vertical, 14)
            .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Theme.rule))
            .textSelection(.enabled)
    }
}

/// Two computers and the link between them, at the top of both windows.
struct ConnectArt: View {
    var joined = false
    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: "laptopcomputer").font(.system(size: 30, weight: .light))
            Image(systemName: joined ? "checkmark.circle.fill" : "ellipsis")
                .font(.system(size: joined ? 18 : 15, weight: .semibold))
                .foregroundStyle(joined ? Theme.good : Color.accentColor)
                .frame(width: 26)
            Image(systemName: "desktopcomputer").font(.system(size: 30, weight: .light))
        }
        .foregroundStyle(.secondary)
        .frame(maxWidth: .infinity)
    }
}

/// What a computer shows when another asks to connect to it.
public struct ConnectRequestView: View {
    public enum Step: Equatable { case match(code: String), finishing, connected }
    let from: String
    let step: Step
    let answer: (String, Bool) -> Void
    let done: () -> Void

    public init(from: String, step: Step, answer: @escaping (String, Bool) -> Void, done: @escaping () -> Void) {
        self.from = from; self.step = step; self.answer = answer; self.done = done
    }

    public var body: some View {
        VStack(spacing: 16) {
            ConnectArt(joined: step == .connected)
            switch step {
            case let .match(code):
                words("“\(from)” wants to connect", "Only connect a computer you own, and only if it shows this code too. They'll share jobs and AI questions, and each can add more of your computers.")
                CodeBox(code)
                HStack(spacing: 10) {
                    Button { answer(code, false) } label: { Text("Don't Connect").frame(maxWidth: .infinity) }
                        .keyboardShortcut(.cancelAction).controlSize(.large)
                    // Return never confirms a code: only a click does.
                    Button { answer(code, true) } label: { Text("Codes Match").frame(maxWidth: .infinity) }
                        .buttonStyle(.borderedProminent).controlSize(.large)
                }
            case .finishing:
                words("Connecting to \(from)", "Finish on \(from) if it's still asking.")
                ProgressView().controlSize(.small)
            case .connected:
                words("Connected", "\(from) and this Mac now work together.")
                Button { done() } label: { Text("Done").frame(maxWidth: .infinity) }
                    .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
            }
        }
        .padding(22)
        .frame(width: 380)
    }

    private func words(_ title: String, _ sub: String) -> some View { ConnectWords(title: title, sub: sub) }
}

struct ConnectWords: View {
    let title: String, sub: String
    var body: some View {
        VStack(spacing: 5) {
            Text(title).font(.system(size: 16, weight: .semibold))
            Text(sub).font(.system(size: 12.5)).foregroundStyle(.secondary)
        }
        .multilineTextAlignment(.center)
        .fixedSize(horizontal: false, vertical: true)
    }
}

/// What the computer that pressed Connect shows.
public struct ConnectingView: View {
    public enum Step: Equatable {
        case asking
        case match(code: String)
        case waiting(code: String)
        case connected
        case failed(String)
    }
    let name: String
    let step: Step
    let approve: () -> Void
    let again: () -> Void
    let close: () -> Void

    public init(name: String, step: Step, approve: @escaping () -> Void, again: @escaping () -> Void, close: @escaping () -> Void) {
        self.name = name; self.step = step; self.approve = approve; self.again = again; self.close = close
    }

    public var body: some View {
        VStack(spacing: 16) {
            ConnectArt(joined: step == .connected)
            switch step {
            case .asking:
                ConnectWords(title: "Asking \(name)", sub: "A window is opening on it.")
                ProgressView().controlSize(.small)
                cancel
            case let .match(code):
                ConnectWords(title: "Is \(name) showing this code?", sub: "If it is, press Codes Match here and on \(name). They'll share jobs and AI models.")
                CodeBox(code)
                HStack(spacing: 10) {
                    cancel
                    Button { approve() } label: { Text("Codes Match").frame(maxWidth: .infinity) }
                        .buttonStyle(.borderedProminent).controlSize(.large)
                }
            case let .waiting(code):
                ConnectWords(title: "Now press Codes Match on \(name)", sub: "It connects as soon as you do.")
                CodeBox(code)
                HStack(spacing: 10) { ProgressView().controlSize(.small); cancel }
            case .connected:
                ConnectWords(title: "Connected", sub: "\(name) and this Mac now work together.")
                Button { close() } label: { Text("Done").frame(maxWidth: .infinity) }
                    .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
            case let .failed(why):
                ConnectWords(title: "Not connected", sub: why)
                HStack(spacing: 10) {
                    cancel
                    Button { again() } label: { Text("Try Again").frame(maxWidth: .infinity) }
                        .buttonStyle(.borderedProminent).controlSize(.large)
                }
            }
        }
        .padding(22)
        .frame(width: 380)
    }

    private var cancel: some View {
        Button { close() } label: { Text("Cancel").frame(maxWidth: .infinity) }
            .keyboardShortcut(.cancelAction).controlSize(.large)
    }
}
