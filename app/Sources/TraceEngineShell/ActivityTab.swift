import Charts
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// Settings › Activity: what the person's apps asked for, and which of
/// their computers did it, over any stretch of time. There is nothing to
/// start here.
struct ActivityTab: View {
    @Bindable var state: AppState
    @State private var allJobs = false
    @State private var clearing = false

    private var history: ActivityHistory { state.history ?? .init(apps: [], answers: [], jobs: [], bars: [], total: 0, jobCount: 0) }
    private var nothing: Bool { history.answers.isEmpty && history.jobs.isEmpty }
    /// The chosen app stays in the menu when it did nothing in this stretch.
    private var names: [String] {
        guard let a = state.historyApp, !history.apps.contains(a) else { return history.apps }
        return [a] + history.apps
    }

    var body: some View {
        Form {
            Section {
                Picker("Show", selection: $state.stretch) {
                    ForEach(Stretch.allCases) { Text($0.title).tag($0) }
                }
                .pickerStyle(.segmented).labelsHidden()
                if names.count > 1 || state.historyApp != nil {
                    Picker("App", selection: $state.historyApp) {
                        Text("All apps").tag(String?.none)
                        ForEach(names, id: \.self) { Text($0).tag(String?.some($0)) }
                    }
                }
                if nothing { empty } else { summary }
            } footer: {
                HStack(alignment: .firstTextBaseline) {
                    Text("Kept on this Mac until you clear it. What was asked isn't saved.")
                        .font(.caption).foregroundStyle(.secondary)
                    Spacer()
                    if !nothing { Button("Clear History…") { clearing = true }.controlSize(.small) }
                }
            }
            if !history.jobs.isEmpty {
                Section("Shared jobs") {
                    ForEach(allJobs ? history.jobs : Array(history.jobs.prefix(5))) { job in row(job) }
                    if history.jobs.count > 5 {
                        Button(allJobs ? "Show Fewer" : history.jobs.count < history.jobCount ? "Show the Last \(history.jobs.count)" : "Show All \(history.jobs.count)") { allJobs.toggle() }
                            .buttonStyle(.link)
                    }
                }
            }
            if !history.answers.isEmpty {
                Section("AI answers") {
                    ForEach(history.answers) { a in
                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 10) {
                                AppIcon(name: a.app).frame(width: 24, height: 24)
                                Text(a.app).lineLimit(1)
                                Spacer()
                                Text(many(a.answers, "answer")).font(.caption).foregroundStyle(.secondary).monospacedDigit()
                            }
                            JobPlaces(activity: a).padding(.leading, 34)
                        }
                    }
                }
            }
            if let pool = state.pool {
                Section {
                    Toggle("Run jobs for my other computers", isOn: Binding(get: { pool.jobs }, set: { state.computers.setJobs($0) }))
                        .disabled(Edition.current.rulesSetBy?(pool) != nil)
                } header: {
                    Text("This Mac")
                } footer: {
                    Text("On once you connect a computer. Each job runs sealed off: it can't see files or the network.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
        }
        .formStyle(.grouped)
        .confirmationDialog("Clear all activity?", isPresented: $clearing) {
            Button("Clear History", role: .destructive) { state.clearHistory() }
        } message: {
            Text("Every answer count and finished job is forgotten. This can't be undone.")
        }
    }

    private var empty: some View {
        VStack(spacing: 6) {
            Image(systemName: "waveform.path.ecg").font(.system(size: 26, weight: .light)).foregroundStyle(.secondary)
            Text(state.stretch == .today ? "Nothing yet today" : "Nothing here yet").font(.system(size: 14, weight: .semibold))
            Text("Use a connected app as you normally would. You'll see here which of your computers did the work.")
                .font(.caption).foregroundStyle(.secondary).multilineTextAlignment(.center)
        }
        .padding(.vertical, 18).frame(maxWidth: .infinity)
    }

    private func many(_ n: Int, _ one: String) -> String { "\(n.formatted()) \(one)\(n == 1 ? "" : "s")" }

    /// The totals, and a bar for each hour, day or month.
    private var summary: some View {
        let bars = history.bars
        let monthly = bars.count > 1 && bars[1].at.timeIntervalSince(bars[0].at) > 26 * 86400
        let unit: Calendar.Component = state.stretch == .today ? .hour : monthly ? .month : .day
        return VStack(alignment: .leading, spacing: 10) {
            Text("\(many(history.total, "answer")) · \(many(history.jobCount, "job"))").font(.system(size: 14, weight: .semibold)).monospacedDigit()
            Chart(bars) { b in
                BarMark(x: .value("When", b.at, unit: unit), y: .value("Answers", b.answers)).foregroundStyle(by: .value("Kind", "Answers"))
                BarMark(x: .value("When", b.at, unit: unit), y: .value("Jobs", b.jobs)).foregroundStyle(by: .value("Kind", "Jobs"))
            }
            .chartForegroundStyleScale(["Answers": Color.accentColor, "Jobs": Color.orange])
            .chartLegend(history.jobCount > 0 && history.total > 0 ? .visible : .hidden)
            .chartYAxis { AxisMarks(values: .automatic(desiredCount: 3)) }
            .frame(height: 110)
        }
        .padding(.vertical, 4)
    }

    private func when(_ d: Date) -> String {
        state.stretch == .today ? d.formatted(date: .omitted, time: .shortened)
            : d.formatted(.dateTime.day().month(.abbreviated).hour().minute())
    }

    private func row(_ job: Job) -> some View {
        let app = job.app
        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 10) {
                Group {
                    if let app { AppIcon(name: app) } else {
                        Image(systemName: "square.stack.3d.up").foregroundStyle(.secondary)
                    }
                }
                .frame(width: 24, height: 24)
                VStack(alignment: .leading, spacing: 1) {
                    Text(job.name).lineLimit(1)
                    Text(([app].compactMap { $0 } + [when(job.createdAt)]).joined(separator: " · ")).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
                Spacer()
                if job.running { Button("Stop") { state.stopJob(job) }.controlSize(.small) }
                else if job.state == "done" { Image(systemName: "checkmark.circle.fill").foregroundStyle(.green) }
                else if job.state == "failed" { Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.orange) }
            }
            if !job.places.isEmpty { JobPlaces(job: job).padding(.leading, 34) }
            else if job.running { ProgressView(value: job.share).padding(.leading, 34) }
            Text(job.places.isEmpty ? job.detail : job.progressText).font(.caption).foregroundStyle(.secondary).padding(.leading, 34)
        }
    }
}

/// The Activity tab with samples, for the preview tool.
@MainActor
public func activityPreview(_ history: ActivityHistory, _ pool: PoolState, _ stretch: Stretch = .week) -> some View {
    let s = AppState()
    s.sample(history.jobs, pool, [], history, stretch)
    return ActivityTab(state: s)
}
