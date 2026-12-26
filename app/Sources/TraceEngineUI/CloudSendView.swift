import SwiftUI
import TraceEngineCore

/// Shown before a question goes to an online model: which app, which model,
/// the exact text that will be sent, and what was swapped out on this Mac.
/// Nothing is sent until the person chooses Send.
public struct CloudSendView: View {
    let question: CloudQuestion
    let decide: (Bool) -> Void
    /// False only for rendering previews, which cannot draw scroll views.
    let scrolls: Bool

    public init(question: CloudQuestion, scrolls: Bool = true, decide: @escaping (Bool) -> Void) {
        self.question = question
        self.scrolls = scrolls
        self.decide = decide
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(alignment: .top, spacing: 14) {
                icon.frame(width: 48, height: 48)
                VStack(alignment: .leading, spacing: 4) {
                    Text("“\(question.appName)” wants to ask an online model")
                        .font(.system(size: 15, weight: .semibold))
                        .fixedSize(horizontal: false, vertical: true)
                    Text("\(question.model) · This is exactly what will be sent.")
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }

            Group {
                if scrolls { ScrollView { sentText } } else { sentText }
            }
            .frame(maxHeight: 220)
            .background(Color.primary.opacity(0.04), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color(nsColor: .separatorColor)))

            VStack(alignment: .leading, spacing: 6) {
                Text(question.swaps.isEmpty ? "Nothing needed swapping out." : "Swapped out on this Mac, put back in the answer")
                    .font(.system(size: 12, weight: .semibold))
                ForEach(question.swaps.prefix(8)) { s in
                    HStack(spacing: 8) {
                        Text(s.placeholder)
                            .font(.system(size: 11.5, design: .monospaced))
                            .foregroundStyle(Color.accentColor)
                            .frame(width: 104, alignment: .leading)
                        Image(systemName: "arrow.left").font(.system(size: 9)).foregroundStyle(.tertiary)
                        Text(s.original).font(.system(size: 12)).lineLimit(1).truncationMode(.middle)
                        Spacer(minLength: 4)
                        Text(s.kindText).font(.system(size: 11)).foregroundStyle(.secondary)
                    }
                }
                if question.swaps.count > 8 {
                    Text("and \(question.swaps.count - 8) more").font(.system(size: 11.5)).foregroundStyle(.secondary)
                }
            }

            if !question.namesChecked {
                Label("Names were checked by pattern only, as no model on this Mac was ready. Read the text above before you send.",
                      systemImage: "exclamationmark.triangle.fill")
                    .font(.system(size: 12))
                    .foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 10) {
                Text("Expires \(question.expiresAt, style: .relative)")
                    .font(.system(size: 11))
                    .foregroundStyle(.tertiary)
                Spacer()
                Button("Don’t Send") { decide(false) }
                    .keyboardShortcut(.cancelAction)
                    .controlSize(.large)
                Button("Send") { decide(true) }
                    .keyboardShortcut(.defaultAction)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
            }
        }
        .padding(20)
        .frame(width: 460)
    }

    private var sentText: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(Array(question.messages.enumerated()), id: \.offset) { _, m in
                VStack(alignment: .leading, spacing: 2) {
                    Text(roleText(m.role))
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(.secondary)
                        .textCase(.uppercase)
                    Text(highlighted(m.text))
                        .font(.system(size: 12.5))
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
    }

    private func roleText(_ role: String) -> String {
        switch role {
        case "system": "Instructions"
        case "user": "Question"
        case "assistant": "Earlier answer"
        case "tool": "Tool result"
        default: role
        }
    }

    /// The text with every placeholder in the accent colour.
    private func highlighted(_ text: String) -> AttributedString {
        var out = AttributedString(text)
        let placeholders = Set(question.swaps.map(\.placeholder))
        for p in placeholders {
            var search = out.startIndex..<out.endIndex
            while let r = out[search].range(of: p) {
                out[r].foregroundColor = .accentColor
                out[r].font = .system(size: 12, design: .monospaced)
                search = r.upperBound..<out.endIndex
            }
        }
        return out
    }

    @ViewBuilder private var icon: some View {
        if let img = Artwork.appIcon(named: question.appName) {
            Image(nsImage: img).resizable().interpolation(.high)
        } else {
            Image(systemName: "app.dashed").font(.system(size: 34, weight: .light)).foregroundStyle(.secondary)
        }
    }
}
