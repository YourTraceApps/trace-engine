import Charts
import SwiftUI
import TraceEngineCore

/// One connected app: how much it asked, and what it may do online.
public struct AppDetailView: View {
    let app: ConnectedApp
    let days: [DayUsage]
    let sent: [CloudSent]
    /// Phones and laptops always ask; their online setting isn't theirs to change.
    let isDevice: Bool
    let onlineSetUp: Bool
    @Binding var policy: OnlinePolicy
    @Binding var jobs: Bool
    let remove: () -> Void
    let done: () -> Void

    public init(app: ConnectedApp, days: [DayUsage], sent: [CloudSent], isDevice: Bool, onlineSetUp: Bool,
                policy: Binding<OnlinePolicy>, jobs: Binding<Bool> = .constant(false), remove: @escaping () -> Void, done: @escaping () -> Void) {
        self.app = app; self.days = days; self.sent = sent; self.isDevice = isDevice
        self.onlineSetUp = onlineSetUp; _policy = policy; _jobs = jobs; self.remove = remove; self.done = done
    }

    private var total: Int { days.reduce(0) { $0 + $1.requests } }
    private var tokens: Int { days.reduce(0) { $0 + $1.promptTokens + $1.completionTokens } }

    public var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 12) {
                AppIcon(name: app.appName).frame(width: 40, height: 40)
                VStack(alignment: .leading, spacing: 2) {
                    Text(app.appName).font(.system(size: 15, weight: .semibold))
                    Text("Connected \(app.createdAt.formatted(date: .abbreviated, time: .omitted)) · \(usedText(app.lastUsedAt))")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
            }
            .padding(20)

            Form {
                Section {
                    Chart(days) { d in
                        BarMark(x: .value("Day", d.date, unit: .day), y: .value("Requests", d.requests))
                            .foregroundStyle(Color.accentColor.gradient)
                            .cornerRadius(3)
                    }
                    .chartXAxis { AxisMarks(values: .stride(by: .day, count: 3)) { _ in
                        AxisValueLabel(format: .dateTime.day().month(.abbreviated))
                    } }
                    .chartYAxis { AxisMarks(position: .leading) }
                    .frame(height: 140)
                    .padding(.vertical, 4)
                } header: {
                    Text("Last 14 days")
                } footer: {
                    Text(total == 0 ? "No requests in the last 14 days."
                         : "\(total) \(total == 1 ? "request" : "requests") · \(tokens.formatted(.number.notation(.compactName))) tokens")
                        .font(.caption).foregroundStyle(.secondary)
                }

                if !isDevice {
                    Section {
                        Toggle("Can run jobs on your computers", isOn: $jobs)
                    } footer: {
                        Text("Jobs run sealed off: they see only what \(app.appName) gives them.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }

                if onlineSetUp {
                    Section {
                        if isDevice {
                            LabeledContent("Online models", value: "Ask each time")
                        } else {
                            Picker("Online models", selection: $policy) {
                                ForEach(OnlinePolicy.allCases) { Text($0.label).tag($0) }
                            }
                        }
                        ForEach(Array(sent.prefix(5).enumerated()), id: \.offset) { _, s in
                            LabeledContent(s.time.formatted(date: .abbreviated, time: .shortened), value: "\(s.model) · \(s.swapText)")
                                .font(.caption)
                        }
                    } header: {
                        Text("Online")
                    } footer: {
                        Text(isDevice
                             ? "Phones and laptops always ask, as they may belong to anyone you share your computers with."
                             : policyNote)
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            .formStyle(.grouped)

            HStack {
                Button("Remove \(app.appName)", role: .destructive, action: remove)
                Spacer()
                Button("Done", action: done).keyboardShortcut(.defaultAction)
            }
            .padding(20)
        }
        .frame(width: 480, height: onlineSetUp ? 640 : 500)
    }

    private var policyNote: String {
        switch policy {
        case .usual: "Follows \"Ask me before each question\" in Models."
        case .ask: "Each online question from \(app.appName) waits for your OK."
        case .allow: "\(app.appName)'s online questions go without asking. Names and numbers are still taken out first."
        case .block: "\(app.appName) can only use the models on this Mac."
        }
    }
}

/// An app's icon, or its first letter.
public struct AppIcon: View {
    let name: String
    /// The size it is shown at, for its letter and corners.
    let size: CGFloat
    public init(name: String, size: CGFloat = 32) { self.name = name; self.size = size }
    public var body: some View {
        if let img = Artwork.appIcon(named: name) {
            Image(nsImage: img).resizable().interpolation(.high)
        } else {
            Text(String(name.prefix(1)).uppercased())
                .font(.system(size: size / 2, weight: .semibold))
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: size / 4, style: .continuous))
        }
    }
}
