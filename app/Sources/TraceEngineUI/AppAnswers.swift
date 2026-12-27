import SwiftUI
import TraceEngineCore

/// One app on the Activity page: its answers, and which computers gave them.
/// Click it to read what it asked lately.
public struct AppAnswers: View {
    let activity: AppActivity
    let asked: [RecentRequest]
    @State private var open: Bool
    @State private var reading: Int?

    public init(activity: AppActivity, asked: [RecentRequest], open: Bool = false) {
        self.activity = activity
        self.asked = asked
        _open = State(initialValue: open)
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Button { withAnimation(.easeOut(duration: 0.18)) { open.toggle() } } label: {
                HStack(spacing: 10) {
                    AppIcon(name: activity.app).frame(width: 24, height: 24)
                    Text(activity.app).lineLimit(1)
                    Spacer()
                    Text("\(activity.answers.formatted()) \(activity.answers == 1 ? "answer" : "answers")")
                        .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                    Image(systemName: "chevron.right").font(.system(size: 10, weight: .semibold)).foregroundStyle(.tertiary)
                        .rotationEffect(.degrees(open ? 90 : 0))
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityHint(open ? "Hides what it asked" : "Shows what it asked")
            JobPlaces(activity: activity).padding(.leading, 34)
            if open { questions.padding(.leading, 34).padding(.top, 6) }
        }
    }

    @ViewBuilder private var questions: some View {
        if asked.isEmpty {
            note("Nothing asked since Trace Engine opened.")
        } else if asked.allSatisfy(\.hidden) {
            note("What phones ask isn't shown.")
        } else {
            VStack(alignment: .leading, spacing: 9) {
                ForEach(asked.filter { !$0.hidden }.prefix(10)) { r in line(r) }
            }
        }
    }

    private func note(_ s: String) -> some View { Text(s).font(.caption).foregroundStyle(.secondary) }

    private func line(_ r: RecentRequest) -> some View {
        let whole = reading == r.id
        return HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text(r.at, style: .time).font(.caption).foregroundStyle(.secondary).monospacedDigit().frame(width: 40, alignment: .leading)
            Text(r.question.isEmpty ? "A picture or file" : whole ? r.question : r.question.replacingOccurrences(of: "\n", with: " "))
                .font(.callout).lineLimit(whole ? nil : 1).fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
            Text(r.by == "This computer" ? "This Mac" : r.by).font(.caption).foregroundStyle(.secondary).lineLimit(1)
        }
        .contentShape(Rectangle())
        .onTapGesture { reading = whole ? nil : r.id }
        .help(whole ? "" : r.question)
    }
}
