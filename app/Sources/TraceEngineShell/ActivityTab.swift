import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// Settings › Activity: what the person's apps asked for, and which of
/// their computers did it. There is nothing to start here.
struct ActivityTab: View {
    @Bindable var state: AppState

    private var answers: [AppActivity] { state.pool?.activity ?? [] }

    var body: some View {
        Form {
            if answers.isEmpty && state.jobList.isEmpty {
                Section {
                    VStack(spacing: 6) {
                        Image(systemName: "waveform.path.ecg").font(.system(size: 26, weight: .light)).foregroundStyle(.secondary)
                        Text("Nothing yet").font(.system(size: 14, weight: .semibold))
                        Text("Use a connected app as you normally would. You'll see here which of your computers did the work.")
                            .font(.caption).foregroundStyle(.secondary).multilineTextAlignment(.center)
                    }
                    .padding(.vertical, 18).frame(maxWidth: .infinity)
                }
            }
            if !state.jobList.isEmpty {
                Section("Shared jobs") { ForEach(state.jobList) { job in row(job) } }
            }
            if !answers.isEmpty {
                Section {
                    ForEach(answers) { a in
                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 10) {
                                AppIcon(name: a.app).frame(width: 24, height: 24)
                                Text(a.app).lineLimit(1)
                                Spacer()
                                Text("\(a.answers) \(a.answers == 1 ? "answer" : "answers")").font(.caption).foregroundStyle(.secondary).monospacedDigit()
                            }
                            JobPlaces(activity: a).padding(.leading, 34)
                        }
                    }
                } header: {
                    Text("AI answers")
                } footer: {
                    Text("Since Trace Engine started. It counts answers and never keeps what was asked.")
                        .font(.caption).foregroundStyle(.secondary)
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
    }

    private func row(_ job: Job) -> some View {
        let app = state.apps.first { $0.id == job.owner }?.appName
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
                    if let app { Text(app).font(.caption).foregroundStyle(.secondary).lineLimit(1) }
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
public func activityPreview(_ jobs: [Job], _ pool: PoolState, _ apps: [ConnectedApp]) -> some View {
    let s = AppState()
    s.sample(jobs, pool, apps)
    return ActivityTab(state: s)
}
