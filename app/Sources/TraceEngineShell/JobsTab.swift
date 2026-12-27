import AppKit
import ImageIO
import SwiftUI
import TraceEngineCore
import TraceEngineUI
import UniformTypeIdentifiers

/// Settings › Jobs: programs run across the person's computers.
struct JobsTab: View {
    @Bindable var state: AppState
    @State private var starting = false
    @State private var over = false
    @State private var note: String?
    @State private var runner = JobRunner()

    var body: some View {
        Form {
            Section {
                drop
                if let note { Text(note).font(.caption).foregroundStyle(.orange).fixedSize(horizontal: false, vertical: true) }
                if let result = runner.result {
                    HStack {
                        Label(result.words, systemImage: result.ok ? "checkmark.circle.fill" : "exclamationmark.triangle.fill")
                            .foregroundStyle(result.ok ? Color.green : .orange)
                            .fixedSize(horizontal: false, vertical: true)
                        Spacer()
                        if let folder = result.folder {
                            Button("Show in Finder") { NSWorkspace.shared.open(folder) }.controlSize(.small)
                        }
                    }
                }
                HStack {
                    VStack(alignment: .leading, spacing: 1) {
                        Text("Have a program of your own?")
                        Text("Run any program built for WebAssembly, once for each file.").font(.caption).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Run a Program…") { starting = true }
                }
            } footer: {
                Text("Trace Engine picks the computers. You don't need to choose.").font(.caption).foregroundStyle(.secondary)
            }
            Section("Recent jobs") {
                if state.jobList.isEmpty {
                    Text("Nothing yet. Jobs you start here, and ones your apps start, show up in this list.")
                        .foregroundStyle(.secondary)
                }
                ForEach(state.jobList) { job in row(job) }
            }
            if let pool = state.pool {
                Section {
                    Toggle("Run jobs for my other computers", isOn: Binding(get: { pool.jobs }, set: { state.computers.setJobs($0); }))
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
        .sheet(isPresented: $starting) {
            NewJobSheet(close: { starting = false }) { program, files, folder in
                starting = false
                if let gateway = state.gatewayBinary { runner.run(gateway: gateway, program: program.path, name: program.deletingPathExtension().lastPathComponent, files: files, folder: folder) }
            }
        }
    }

    /// Drop photos and they run, with nothing to choose.
    private var drop: some View {
        VStack(spacing: 8) {
            Image(systemName: "photo.on.rectangle.angled").font(.system(size: 26, weight: .light))
                .foregroundStyle(over ? Color.accentColor : .secondary)
            Text("Drop photos here to make them smaller").font(.system(size: 14, weight: .semibold))
            Text("Your computers share them out. The copies go in a folder in Downloads, and your originals stay as they are.")
                .font(.caption).foregroundStyle(.secondary).multilineTextAlignment(.center)
            Button("Choose Photos…") {
                let p = NSOpenPanel()
                p.message = "Choose photos, or a folder of them"
                p.allowedContentTypes = [.image, .folder]
                p.allowsMultipleSelection = true; p.canChooseDirectories = true
                if p.runModal() == .OK { photos(p.urls) }
            }
            .buttonStyle(.borderedProminent)
        }
        .padding(.horizontal, 24).frame(maxWidth: .infinity).padding(.vertical, 16)
        .background(over ? Color.accentColor.opacity(0.08) : .clear, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous)
            .strokeBorder(over ? Color.accentColor : Theme.rule, style: StrokeStyle(lineWidth: 1.5, dash: [5, 4])))
        .dropDestination(for: URL.self) { urls, _ in photos(urls); return true } isTargeted: { over = $0 }
    }

    private func photos(_ urls: [URL]) {
        note = nil
        guard let gateway = state.gatewayBinary else { return }
        Task {
            let ready = await Task.detached { PhotoFiles.gather(urls) }.value
            guard !ready.files.isEmpty else { note = "There are no photos there that Trace Engine can read."; return }
            if ready.skipped > 0 { note = "\(ready.skipped) \(ready.skipped == 1 ? "file wasn't a photo" : "files weren't photos") and stayed out." }
            runner.run(gateway: gateway, program: "photos", name: "\(ready.files.count) \(ready.files.count == 1 ? "photo" : "photos")",
                       files: ready.files, folder: ready.folder, temporary: ready.temporary)
        }
    }

    private func row(_ job: Job) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack {
                Image(systemName: job.running ? "gearshape.2" : job.state == "done" ? "checkmark.circle.fill"
                      : job.state == "failed" ? "exclamationmark.circle.fill" : "stop.circle")
                    .foregroundStyle(job.state == "done" ? Color.green : job.state == "failed" ? .orange : .secondary)
                    .frame(width: 20)
                Text(job.name).lineLimit(1)
                Spacer()
                if job.running { Button("Stop") { state.stopJob(job) }.controlSize(.small) }
            }
            if !job.places.isEmpty { JobPlaces(job: job).padding(.leading, 28) }
            else if job.running { ProgressView(value: job.share).padding(.leading, 28) }
            Text(job.places.isEmpty ? job.detail : job.progressText).font(.caption).foregroundStyle(.secondary).padding(.leading, 28)
        }
    }
}

private struct NewJobSheet: View {
    let close: () -> Void
    let run: (URL, [URL], URL) -> Void
    @State private var program: URL?
    @State private var files: [URL] = []
    @State private var folder = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
        .appendingPathComponent("Trace Engine results", isDirectory: true)

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 4) {
                Text("New Job").font(.system(size: 15, weight: .semibold))
                Text("The program runs once for each file, spread across your computers. It needs to be built for WebAssembly (a .wasm file), so the same one runs on every kind of computer.")
                    .font(.system(size: 12.5)).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 12) {
                line("Program", program?.lastPathComponent ?? "None chosen") {
                    program = pick("Choose a program", types: [UTType(filenameExtension: "wasm") ?? .data], many: false)?.first ?? program
                }
                line("Files", files.isEmpty ? "None: it runs once" : files.count == 1 ? files[0].lastPathComponent : "\(files.count) files") {
                    files = pick("Choose the files to work through", types: [.item], many: true) ?? files
                }
                line("Save results in", folder.lastPathComponent) {
                    let p = NSOpenPanel()
                    p.canChooseDirectories = true; p.canChooseFiles = false; p.canCreateDirectories = true
                    p.message = "Choose where results go"
                    if p.runModal() == .OK, let u = p.url { folder = u }
                }
            }
            HStack(spacing: 10) {
                Spacer()
                Button("Cancel", action: close).keyboardShortcut(.cancelAction).controlSize(.large)
                Button("Run") { if let program { run(program, files, folder) } }
                    .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
                    .disabled(program == nil)
            }
        }
        .padding(20)
        .frame(width: 440)
    }

    private func line(_ title: String, _ value: String, _ choose: @escaping () -> Void) -> some View {
        GridRow {
            Text(title).foregroundStyle(.secondary)
            Text(value).lineLimit(1).truncationMode(.middle).frame(maxWidth: .infinity, alignment: .leading)
            Button("Choose…", action: choose)
        }
    }

    private func pick(_ message: String, types: [UTType], many: Bool) -> [URL]? {
        let p = NSOpenPanel()
        p.message = message
        p.allowedContentTypes = types
        p.allowsMultipleSelection = many
        return p.runModal() == .OK ? p.urls : nil
    }
}

/// Runs a job the way the command line does, which gives it to the gateway,
/// waits, and saves what the program makes.
@MainActor
@Observable
final class JobRunner {
    struct Result { let ok: Bool; let words: String; let folder: URL? }
    private(set) var result: Result?

    func run(gateway: URL, program: String, name: String, files: [URL], folder: URL, temporary: URL? = nil) {
        result = nil
        let p = Process()
        p.executableURL = gateway
        p.arguments = ["run", program, "--out", folder.path, "--name", name]
            + (files.isEmpty ? [] : ["--each"] + files.map(\.path))
        let log = FileManager.default.temporaryDirectory.appendingPathComponent("trace-engine-job-\(UUID().uuidString).txt")
        FileManager.default.createFile(atPath: log.path, contents: nil, attributes: [.posixPermissions: 0o600])
        p.standardOutput = FileHandle.nullDevice
        p.standardError = try? FileHandle(forWritingTo: log)
        p.terminationHandler = { p in
            let ok = p.terminationStatus == 0
            let said = (try? String(contentsOf: log, encoding: .utf8)) ?? ""
            try? FileManager.default.removeItem(at: log)
            if let temporary { try? FileManager.default.removeItem(at: temporary) }
            let last = said.split(separator: "\n").last { !$0.hasPrefix("  ") }.map(String.init) ?? ""
            Task { @MainActor in
                let made = FileManager.default.fileExists(atPath: folder.path)
                self.result = Result(ok: ok, words: ok ? "Finished." : last.isEmpty ? "It didn't finish." : last,
                                     folder: made ? folder : nil)
            }
        }
        do { try p.run() } catch { result = Result(ok: false, words: "The job couldn't start.", folder: nil) }
    }
}

/// The photos among what someone dropped, ready for the photo job, which
/// reads JPEG and PNG. Anything else the Mac can open, such as an iPhone's
/// HEIC, is first saved as a JPEG in a temporary folder.
enum PhotoFiles {
    struct Ready: Sendable { var files: [URL] = []; var skipped = 0; var folder: URL; var temporary: URL? }

    static func gather(_ urls: [URL]) -> Ready {
        let fm = FileManager.default
        var all: [URL] = []
        for u in urls {
            if (try? u.resourceValues(forKeys: [.isDirectoryKey]))?.isDirectory == true {
                let inside = fm.enumerator(at: u, includingPropertiesForKeys: [.isRegularFileKey], options: [.skipsHiddenFiles, .skipsPackageDescendants])
                while let f = inside?.nextObject() as? URL {
                    if (try? f.resourceValues(forKeys: [.isRegularFileKey]))?.isRegularFile == true { all.append(f) }
                }
            } else { all.append(u) }
        }
        let stamp = DateFormatter()
        stamp.locale = Locale(identifier: "en_US_POSIX")
        stamp.dateFormat = "yyyy-MM-dd HH.mm.ss"
        var out = Ready(folder: fm.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("Smaller photos \(stamp.string(from: Date()))", isDirectory: true))
        for f in all.prefix(10_000) {
            let type = UTType(filenameExtension: f.pathExtension)
            if type == .jpeg || type == .png { out.files.append(f); continue }
            guard type?.conforms(to: .image) == true else { out.skipped += 1; continue }
            if out.temporary == nil {
                let t = fm.temporaryDirectory.appendingPathComponent("trace-engine-photos-\(UUID().uuidString)", isDirectory: true)
                try? fm.createDirectory(at: t, withIntermediateDirectories: true)
                out.temporary = t
            }
            // Its own folder, so two photos of the same name stay apart.
            let own = out.temporary!.appendingPathComponent("\(out.files.count)", isDirectory: true)
            try? fm.createDirectory(at: own, withIntermediateDirectories: true)
            let to = own.appendingPathComponent(f.deletingPathExtension().lastPathComponent + ".jpg")
            if jpeg(f, to) { out.files.append(to) } else { out.skipped += 1 }
        }
        out.skipped += max(0, all.count - 10_000)
        return out
    }

    private static func jpeg(_ from: URL, _ to: URL) -> Bool {
        guard let src = CGImageSourceCreateWithURL(from as CFURL, nil),
              let dst = CGImageDestinationCreateWithURL(to as CFURL, UTType.jpeg.identifier as CFString, 1, nil) else { return false }
        CGImageDestinationAddImageFromSource(dst, src, 0, [kCGImageDestinationLossyCompressionQuality: 0.95] as CFDictionary)
        return CGImageDestinationFinalize(dst)
    }
}

/// The Jobs tab with sample jobs, for the preview tool.
@MainActor
public func jobsPreview(_ jobs: [Job], _ pool: PoolState) -> some View {
    let s = AppState()
    s.sample(jobs, pool)
    return JobsTab(state: s)
}
