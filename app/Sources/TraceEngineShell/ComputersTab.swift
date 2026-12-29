import AppKit
import Observation
import SwiftUI
import TraceEngineCore
import TraceEngineUI

/// Settings › Computers: this Mac and the computers working with it, and the
/// two ways to pair: adding another computer, or waiting to be added.
@MainActor
@Observable
public final class ComputersController {
    enum AddStep: Equatable {
        case choosing
        case check(NearbyComputer, code: String)
        case approving(NearbyComputer, code: String)
        case connected(NearbyComputer)
        case failed(NearbyComputer, String)
    }

    private let client: AdminClient
    public private(set) var pool: PoolState?
    /// The computers on this network, and the others seen there. One that
    /// was there moments ago stays, since an announcement can go missing.
    private(set) var around = Around()
    private(set) var looked = false
    private var lastSeen: [String: Date] = [:]
    private(set) var addStep: AddStep = .choosing
    private(set) var joinError: String?
    private(set) var listError: String?
    /// The computer that asked to add this one. Once joined the gateway no
    /// longer says, so it is kept from while the code was showing.
    private(set) var joinFromName = ""
    private var joinSeenOpen = false
    private var approveTask: Task<Void, Never>?
    private var helloTask: Task<Void, Never>?
    /// The computer being asked for a code, while that runs.
    private(set) var choosing: NearbyComputer?

    var showAdd = false
    /// Adding a Linux server: whether the sheet is open, the address typed,
    /// what is happening now, and how it ended.
    var showServer = false
    var serverAddress = ""
    private(set) var serverStep: String?
    private(set) var serverEnd: (ok: Bool, words: String)?
    private var serverWork: Process?
    /// The program that does it, set by the app.
    @ObservationIgnored var gateway: () -> URL? = { nil }
    var showJoin = false
    var showPhone = false
    /// The phone the person is being asked about removing.
    var phoneToRemove: PoolState.Phone?
    private(set) var phoneError: String?
    private(set) var copied = false
    private var phoneSeenOpen = false
    private var copyTask: Task<Void, Never>?
    /// The QR code for the link last drawn, so it is made once per link.
    private var qrLink = ""
    private(set) var qrImage: CGImage?

    init(client: AdminClient) { self.client = client }

    /// Sample data, for the preview tool.
    func sample(_ pool: PoolState, _ around: Around) {
        self.pool = pool; self.around = around; looked = true
        storage = SharedStorage(on: true, folder: NSHomeDirectory() + "/Trace Storage", freeGB: 120)
    }

    // MARK: For an edition (see Edition)

    /// Shows problem under the list of computers, or clears it with nil.
    public func report(_ problem: String?) { listError = problem }
    /// Shows problem in the Join sheet, or clears it with nil.
    public func reportJoin(_ problem: String?) { joinError = problem }


    func pauseSharing() {
        Task {
            do {
                try await client.pauseSharing()
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    // MARK: Polling

    public func refresh() async {
        if let p = try? await client.pool() {
            pool = p
            if !p.join.fromName.isEmpty { joinFromName = p.join.fromName }
            if p.join.open { joinSeenOpen = true }
            if p.phonePairing.open { phoneSeenOpen = true }
        }
    }

    /// Reads the gateway every second for as long as the caller's view is on
    /// screen; SwiftUI cancels the task when it goes.
    func poll() async {
        while !Task.isCancelled {
            await refresh()
            try? await Task.sleep(for: .seconds(1))
        }
    }

    /// Looks around the network while the tab is showing.
    func pollAround() async {
        while !Task.isCancelled {
            if !showAdd, let now = try? await client.around() {
                let at = Date()
                func keep(_ new: [NearbyComputer], _ old: [NearbyComputer], but gone: Set<String> = []) -> [NearbyComputer] {
                    for c in new { lastSeen[c.id] = at }
                    let still = old.filter { c in
                        !new.contains { $0.id == c.id } && !gone.contains(c.name) && at.timeIntervalSince(lastSeen[c.id] ?? .distantPast) < 20
                    }
                    return (new + still).sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
                }
                let mine = Set((pool?.members ?? []).map(\.id))
                let ready = keep(now.computers, around.computers).filter { !mine.contains($0.id) }
                around = Around(computers: ready, others: keep(now.others, around.others, but: Set(ready.map(\.name))))
                looked = true
            }
            try? await Task.sleep(for: .seconds(2))
        }
    }

    func setFindable(_ on: Bool) {
        Task {
            do { try await client.setFindable(on); listError = nil } catch { listError = Self.words(error) }
            await refresh()
        }
    }

    // MARK: Adding a computer

    /// One hello at a time: a second choice while one runs is ignored.
    func choose(_ computer: NearbyComputer) {
        guard choosing == nil else { return }
        addStep = .choosing
        choosing = computer
        showAdd = true
        helloTask = Task {
            defer { if !Task.isCancelled { choosing = nil } } // cancelAdd clears it itself
            do {
                let code = try await client.hello(computer.id)
                if Task.isCancelled { return }
                addStep = .check(computer, code: code)
            } catch is CancellationError {
            } catch {
                if Task.isCancelled { return }
                addStep = .failed(computer, Self.words(error))
            }
        }
    }

    func approve() {
        guard case let .check(computer, code) = addStep else { return }
        addStep = .approving(computer, code: code)
        approveTask = Task {
            do {
                try await client.approveComputer(computer.id)
                around.computers.removeAll { $0.id == computer.id }
                addStep = .connected(computer)
            } catch is CancellationError {
            } catch {
                if Task.isCancelled { return }
                addStep = .failed(computer, Self.words(error))
            }
            await refresh()
        }
    }

    func cancelAdd() {
        helloTask?.cancel()
        helloTask = nil
        choosing = nil
        approveTask?.cancel()
        approveTask = nil
        showAdd = false
        addStep = .choosing
    }

    // MARK: Storage

    private(set) var storage: SharedStorage?
    private(set) var storageError: String?
    /// The computer whose drive is being opened.
    private(set) var openingDrive: String?

    func lookAtStorage() async {
        if let now = try? await client.storage() { storage = now }
    }

    func setStorage(_ on: Bool, folder: String = "") {
        Task {
            do { try await client.setStorage(on, folder: folder); storageError = nil } catch { storageError = Self.words(error) }
            await lookAtStorage()
        }
    }

    func chooseStorageFolder() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true; panel.canChooseFiles = false; panel.canCreateDirectories = true
        panel.prompt = "Use This Folder"
        panel.message = "Choose a folder for files from your other computers. Files already in it are shared with them too."
        NSApp.activate()
        if panel.runModal() == .OK, let url = panel.url { setStorage(true, folder: url.path) }
    }

    /// Opens another computer's storage as a drive, and shows it in Finder.
    func openDrive(_ id: String, _ name: String) {
        guard openingDrive == nil else { return }
        openingDrive = id
        Task {
            defer { openingDrive = nil }
            do {
                let at = try await client.drive(of: id).open()
                storageError = nil
                NSWorkspace.shared.open(at)
                _ = try? await client.used(.storage, on: name)
            } catch is DriveError {
                storageError = "macOS couldn’t open \(name)’s storage. Try again."
            } catch { storageError = Self.words(error) }
        }
    }

    // MARK: Adding a server

    /// Runs the gateway's own "add" command, which logs in with the person's
    /// SSH, puts Trace Engine there if it needs to, and compares the codes.
    func addServer() {
        let to = serverAddress.trimmingCharacters(in: .whitespaces)
        guard serverWork == nil, !to.isEmpty else { return }
        guard let program = gateway() else { serverEnd = (false, "Part of Trace Engine is missing. Install it again."); return }
        let p = Process(), pipe = Pipe()
        p.executableURL = program
        p.arguments = ["add", to, "--state-dir", client.folder.url.path]
        p.standardOutput = pipe
        p.standardError = pipe
        p.standardInput = FileHandle.nullDevice
        do { try p.run() } catch { serverEnd = (false, "That couldn’t be started. Try again."); return }
        serverWork = p; serverEnd = nil; serverStep = "Logging in…"
        Task {
            var said: [String] = [], steps = 0
            do {
                for try await line in pipe.fileHandleForReading.bytes.lines {
                    said.append(line)
                    if line.hasSuffix("…") { serverStep = line; steps = said.count }
                }
            } catch {}
            await Task.detached { p.waitUntilExit() }.value
            guard serverWork === p else { return } // closed meanwhile
            serverWork = nil; serverStep = nil
            let end = said.dropFirst(steps).joined(separator: "\n")
            serverEnd = (p.terminationStatus == 0, end.isEmpty ? "It stopped before it finished. Try again." : end)
            await refresh()
        }
    }

    func endServer() {
        let p = serverWork
        serverWork = nil; serverStep = nil; serverEnd = nil; showServer = false
        p?.terminate()
    }

    /// Sample data, for the preview tool.
    func sampleServer(_ step: String?, _ end: (Bool, String)?) { serverAddress = "you@home-server"; serverStep = step; serverEnd = end.map { (ok: $0.0, words: $0.1) } }

    // MARK: What this Mac shares

    /// Saves at once; the tab then shows what the gateway now says.
    func setRules(share: Bool? = nil, onlyIdle: Bool? = nil, notOnBattery: Bool? = nil, maxMemoryPct: Int? = nil,
                  stayAwake: Bool? = nil, combine: Bool? = nil, autoWake: Bool? = nil) {
        Task {
            do {
                try await client.setRules(share: share, onlyIdle: onlyIdle, notOnBattery: notOnBattery,
                                          maxMemoryPct: maxMemoryPct, stayAwake: stayAwake, combine: combine, autoWake: autoWake)
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    func setJobs(_ on: Bool) {
        Task {
            do {
                try await client.setJobs(on)
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    func resumeSharing() {
        Task {
            do {
                try await client.resumeSharing()
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    func wake(_ id: String) {
        Task {
            do {
                try await client.wakeComputer(id)
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    func remove(_ member: PoolState.Member) {
        Task {
            do {
                try await client.removeComputer(member.id)
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    // MARK: Phones and laptops

    func beginPhone() {
        phoneError = nil
        phoneSeenOpen = false
        copied = false
        Task {
            do {
                try await client.openPhonePairing()
                await refresh() // so an earlier "connected" doesn't flash up
                showPhone = true
            } catch {
                listError = Self.words(error)
            }
        }
    }

    /// Allows the code the person was looking at, not whatever is current.
    func allowPhone(_ code: String) {
        guard !code.isEmpty else { return }
        phoneError = nil
        Task {
            do { try await client.allowPhone(code: code) } catch { phoneError = Self.words(error) }
            await refresh()
        }
    }

    func rejectPhone() {
        phoneError = nil
        Task {
            try? await client.rejectPhone()
            await refresh()
        }
    }

    /// Ends the window, whether the person cancelled, closed the sheet or is done.
    func endPhone() {
        showPhone = false
        copied = false
        Task {
            try? await client.closePhonePairing()
            await refresh()
        }
    }

    /// Copies the link without showing it.
    func copyLink() {
        guard let link = pool?.phonePairing.url, !link.isEmpty else { return }
        NSPasteboard.general.clearContents()
        copied = NSPasteboard.general.setString(link, forType: .string)
        copyTask?.cancel()
        copyTask = Task {
            try? await Task.sleep(for: .seconds(2))
            if !Task.isCancelled { copied = false }
        }
    }

    func removePhone(_ phone: PoolState.Phone) {
        phoneToRemove = nil
        Task {
            do {
                try await client.removePhone(phone.id)
                listError = nil
            } catch {
                listError = Self.words(error)
            }
            await refresh()
        }
    }

    enum PhoneStep: Equatable {
        case waiting
        case scan(link: String)
        case noAddress
        case check(name: String, code: String)
        case allowing(name: String, code: String)
        case done(name: String)
        case stopped
    }

    var phoneStep: PhoneStep {
        guard let pp = pool?.phonePairing else { return .waiting }
        if !pp.phoneID.isEmpty { return .done(name: pp.phoneName) }
        if pp.open {
            if !pp.code.isEmpty {
                return pp.allowed ? .allowing(name: pp.phoneName, code: pp.code) : .check(name: pp.phoneName, code: pp.code)
            }
            return pp.hasAddress ? .scan(link: pp.url) : .noAddress
        }
        return phoneSeenOpen ? .stopped : .waiting
    }

    /// The picture for a link, drawn once.
    func qr(for link: String) -> CGImage? {
        if link != qrLink {
            qrLink = link
            qrImage = PhoneQR.image(for: link)
        }
        return qrImage
    }

    // MARK: Waiting to be added

    func beginJoin() {
        joinError = nil
        Edition.current.joinReset?()
        joinSeenOpen = false
        joinFromName = ""
        Task {
            do {
                try await client.openJoin()
                await refresh() // so an earlier "joined" doesn't flash up
                showJoin = true
            } catch {
                listError = Self.words(error)
            }
        }
    }

    /// Confirms the code the person was looking at, not whatever is current.
    func confirmCode(_ code: String) {
        guard !code.isEmpty else { return }
        joinError = nil
        Task {
            do { try await client.confirmJoin(code: code) } catch { joinError = Self.words(error) }
            await refresh()
        }
    }

    func rejectCode() {
        joinError = nil
        Task {
            try? await client.rejectJoin()
            await refresh()
        }
    }

    /// Ends the wait, whether the person cancelled, closed the sheet or is done.
    func endJoin() {
        showJoin = false
        Edition.current.joinReset?()
        Task {
            try? await client.closeJoin()
            await refresh()
        }
    }

    enum JoinStep: Equatable {
        case waiting
        /// Joining a computer that needs no code.
        case expected
        case match(from: String, code: String)
        case finishing(from: String)
        case joined(from: String)
        case stopped
    }

    var joinStep: JoinStep {
        guard let join = pool?.join else { return .waiting }
        let busy = Edition.current.joining?() == true
        let name = joinFromName.isEmpty ? (pool?.members.last?.name ?? "Your other computer") : joinFromName
        if join.joined { return .joined(from: name) }
        if join.open {
            if !join.code.isEmpty { return join.confirmed ? .finishing(from: name) : .match(from: name, code: join.code) }
            return join.expected || busy ? .expected : .waiting
        }
        if busy { return .expected }
        return joinSeenOpen ? .stopped : .waiting
    }

    /// What the gateway said, as it said it.
    public static func words(_ error: Error) -> String {
        switch error {
        case GatewayError.refused(_, let message): message
        case GatewayError.notRunning: "Trace Engine isn't running."
        case GatewayError.unreachable: "Couldn't reach that computer. Try again."
        default: error.localizedDescription
        }
    }
}

struct ComputersTab: View {
    @Bindable var computers: ComputersController
    var jobs: [Job] = []
    var openModels: () -> Void = {}

    private var edition: Edition { Edition.current }
    /// False when computers are not removed here.
    private var removable: Bool { computers.pool.map { edition.removable?($0) ?? true } ?? true }

    /// What to do about a computer that didn't wake.
    private static func wakeWords(_ pool: PoolState) -> String? {
        let names = pool.members.filter { $0.status?.away == true && $0.status?.waking == "failed" }.map(\.name)
        guard !names.isEmpty else { return nil }
        return "Press a key on \(names.formatted(.list(type: .and))) to wake it. To wake a computer from here, it has to allow that: on a Mac, “Wake for network access” in System Settings; on Windows, “Allow this device to wake the computer” for its network adapter in Device Manager. A cable works best."
    }

    var body: some View {
        Form {
            if let top = edition.computersTop?(computers) { top }
            if let pool = computers.pool {
                Section {
                    ComputerMap(together: Together(pool, jobs: jobs), remove: removable ? { machine in
                        if let member = pool.members.first(where: { $0.id == machine.id }) { computers.remove(member) }
                    } : nil, wake: { computers.wake($0.id) })
                    if let words = Self.wakeWords(pool) { Text(words).font(.caption).foregroundStyle(.secondary) }
                    notes
                }
            }
            if let pool = computers.pool { modelsSection(pool) }
            if let pool = computers.pool, !pool.members.isEmpty { storageSection(pool) }
            NetworkSection(computers: computers)
            if let pool = computers.pool, !pool.members.isEmpty {
                sharesSection(pool)
            }
            phonesSection
        }
        .formStyle(.grouped)
        .task { await computers.poll() }
        .task { await computers.pollAround() }
        .sheet(isPresented: $computers.showAdd, onDismiss: { computers.cancelAdd() }) {
            ConnectSheet(computers: computers)
        }
        .sheet(isPresented: $computers.showPhone, onDismiss: { computers.endPhone() }) {
            PhoneSheet(computers: computers)
        }
        .alert("Remove \(computers.phoneToRemove?.name ?? "")?", isPresented: Binding(
            get: { computers.phoneToRemove != nil }, set: { if !$0 { computers.phoneToRemove = nil } }
        ), presenting: computers.phoneToRemove) { phone in
            Button("Cancel", role: .cancel) {}
            Button("Remove", role: .destructive) { computers.removePhone(phone) }
        } message: { phone in
            Text("It will need to scan a new code to ask your computers again.")
        }
        .sheet(isPresented: $computers.showServer, onDismiss: { computers.endServer() }) { ServerSheet(computers: computers) }
        .sheet(isPresented: $computers.showJoin, onDismiss: { computers.endJoin() }) {
            JoinSheet(computers: computers)
        }
    }

    /// The AI models on the other computers, and the way to use one.
    @ViewBuilder private func modelsSection(_ pool: PoolState) -> some View {
        let having = pool.members.filter { !($0.status?.away ?? true) && !($0.status?.models ?? []).isEmpty }
        if !having.isEmpty {
            Section {
                ForEach(having) { m in
                    HStack(spacing: 10) {
                        Image(systemName: "cpu").foregroundStyle(.secondary).frame(width: 24)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(m.name)
                            Text((m.status?.models ?? []).sorted().joined(separator: ", "))
                                .font(.caption).foregroundStyle(.secondary).lineLimit(2)
                        }
                        Spacer()
                        Button("Use a Model…", action: openModels)
                    }
                }
            } header: {
                Text("AI models on your other computers")
            }
        }
    }

    private func storageSection(_ pool: PoolState) -> some View {
        Section {
            ForEach(pool.members) { m in
                let away = m.status?.away ?? true
                HStack(spacing: 10) {
                    Image(systemName: "externaldrive").foregroundStyle(away ? .tertiary : .secondary).frame(width: 24)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(m.name)
                        if away {
                            Text("Away").font(.caption).foregroundStyle(.secondary)
                        } else if let free = m.status?.freeDiskGB, free >= 1 {
                            Text("\(Int(free).formatted()) GB free").font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    Spacer()
                    if computers.openingDrive == m.id { ProgressView().controlSize(.small) }
                    Button("Open in Finder") { computers.openDrive(m.id, m.name) }.controlSize(.small)
                        .disabled(away || computers.openingDrive != nil)
                        .accessibilityLabel("Open \(m.name)’s storage in Finder")
                }
            }
            if let mine = computers.storage {
                Toggle(isOn: Binding(get: { mine.on }, set: { computers.setStorage($0) })) {
                    VStack(alignment: .leading, spacing: 1) {
                        Text("Let my other computers keep files on this Mac")
                        Text(mine.on ? "In \((mine.folder as NSString).abbreviatingWithTildeInPath). They reach only this folder." : "They reach one folder, and nothing else.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
                if mine.on {
                    HStack {
                        Button("Show Folder") { NSWorkspace.shared.open(URL(fileURLWithPath: mine.folder)) }.controlSize(.small)
                        Button("Change…") { computers.chooseStorageFolder() }.controlSize(.small)
                    }
                }
            }
            if let err = computers.storageError { Text(err).font(.caption).foregroundStyle(.orange) }
        } header: {
            Text("Storage")
        } footer: {
            Text("A computer’s storage opens like a drive. A file you delete from it stays there for 30 days.")
                .font(.caption).foregroundStyle(.secondary)
        }
        .task { await computers.lookAtStorage() }
    }

    @ViewBuilder private var notes: some View {
        ForEach((computers.pool?.members ?? []).filter { $0.status?.away == false && $0.status?.version.isEmpty == false }) { m in
            Text(m.status?.version == "older"
                 ? "\(m.name) has an older Trace Engine. What both versions can do still works. Update it there for the rest."
                 : "\(m.name) has a newer Trace Engine. What both versions can do still works. Update this Mac for the rest.")
                .font(.caption).foregroundStyle(.secondary)
        }
        if let line = computers.pool?.lastAnswerLine(thisComputer: "This Mac") {
            Text(line).font(.caption).foregroundStyle(.secondary)
        }
        if let note = computers.pool?.fallbackNote {
            Text(note).font(.caption).foregroundStyle(.secondary)
        }
        if let err = computers.listError {
            Text(err).font(.caption).foregroundStyle(.orange)
        }
    }

    private var phonesSection: some View {
        let managedBy = computers.pool.flatMap { edition.phonesManagedBy?($0) }
        return phonesSection(managedBy: managedBy)
    }

    private func phonesSection(managedBy: String?) -> some View {
        Section {
            ForEach(computers.pool?.phones ?? []) { phone in
                HStack(spacing: 10) {
                    Image(systemName: "iphone").foregroundStyle(.secondary).frame(width: 24)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(phone.name)
                        if !phone.addedBy.isEmpty {
                            Text("Added on \(phone.addedBy)").font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    Spacer()
                    // Someone else may add and remove them.
                    if let managedBy {
                        Text("Managed by \(managedBy)").font(.caption).foregroundStyle(.secondary)
                    } else {
                        Button("Remove", role: .destructive) { computers.phoneToRemove = phone }.controlSize(.small)
                    }
                }
            }
            if computers.pool?.phones.isEmpty ?? true {
                Text("Ask your computers from your phone or laptop, with Trace Chat.").foregroundStyle(.secondary)
            }
            if managedBy == nil {
                HStack {
                    Button("Add a Phone or Laptop…") { computers.beginPhone() }
                    Spacer()
                }
            }
        } header: {
            Text("Phones and laptops")
        }
    }

    private func sharesSection(_ pool: PoolState) -> some View {
        // Rules someone else sets are shown, not changed here, except
        // pausing.
        let setBy = edition.rulesSetBy?(pool)
        let note = setBy == nil ? edition.rulesNote?(pool) : nil
        return Section {
            if let setBy {
                Text("Set by \(setBy)").font(.caption).foregroundStyle(.secondary)
            }
            Group {
            Toggle(isOn: Binding(get: { pool.rules.share }, set: { computers.setRules(share: $0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Share this Mac with your other computers")
                    Text("Off: this Mac can still ask your other computers, but does no work for them.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            Toggle(isOn: Binding(get: { pool.rules.onlyIdle }, set: { computers.setRules(onlyIdle: $0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Only when I'm not using it")
                    Text(pool.idleKnown
                         ? "No typing or pointer movement for a few minutes, and no full-screen app in front."
                         : "On this computer, sharing waits while this is on.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if pool.laptop {
                Toggle("Not on battery", isOn: Binding(get: { pool.rules.notOnBattery }, set: { computers.setRules(notOnBattery: $0) }))
            }
            Toggle(isOn: Binding(get: { pool.rules.stayAwake }, set: { computers.setRules(stayAwake: $0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Stay awake for your other computers")
                    Text(pool.laptop
                         ? "While it's plugged in and sharing. The screen can still turn off. Keep the lid open."
                         : "While it's sharing. The screen can still turn off.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            Toggle(isOn: Binding(get: { pool.rules.autoWake }, set: { computers.setRules(autoWake: $0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Wake your other computers when you need them")
                    Text("When you use a model, app or folder on one that is asleep.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            Toggle(isOn: Binding(get: { pool.rules.combine }, set: { computers.setRules(combine: $0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Run big AI models together")
                    Text("For models too big for one computer. Turn it on for each computer that takes part, and only with computers you trust.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            Picker("Use at most", selection: Binding(get: { pool.rules.maxMemoryPct }, set: { computers.setRules(maxMemoryPct: $0) })) {
                ForEach([25, 50, 75, 90], id: \.self) { Text("\($0)% of memory").tag($0) }
            }
            Toggle(isOn: Binding(get: { pool.jobs }, set: { computers.setJobs($0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Run jobs for your other computers")
                    Text("On once you connect a computer. Each job runs sealed off: it can't see your files or the network.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            }
            .disabled(setBy != nil)
            if let line = pool.sharingLine() {
                HStack {
                    Text(line).foregroundStyle(.secondary)
                    Spacer()
                    if pool.paused {
                        Button("Resume") { computers.resumeSharing() }.controlSize(.small)
                    } else if setBy != nil {
                        Button("Pause Sharing for an Hour") { computers.pauseSharing() }.controlSize(.small)
                    }
                }
            }
        } header: {
            Text("What this Mac shares")
        } footer: {
            if let note {
                Text(note).font(.caption).foregroundStyle(.secondary)
            }
        }
    }
}

private struct ConnectSheet: View {
    @Bindable var computers: ComputersController

    var body: some View {
        ConnectingView(name: name, step: step, approve: { computers.approve() },
                       again: { if case let .failed(c, _) = computers.addStep { computers.choose(c) } },
                       close: { computers.cancelAdd() })
    }

    private var name: String {
        switch computers.addStep {
        case .choosing: computers.choosing?.name ?? "the other computer"
        case let .check(c, _), let .approving(c, _), let .connected(c), let .failed(c, _): c.name
        }
    }

    private var step: ConnectingView.Step {
        switch computers.addStep {
        case .choosing: .asking
        case let .check(_, code): .match(code: code)
        case let .approving(_, code): .waiting(code: code)
        case .connected: .connected
        case let .failed(_, why): .failed(why)
        }
    }
}

struct ServerSheet: View {
    @Bindable var computers: ComputersController

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Add a Linux Server").font(.system(size: 15, weight: .semibold))
            if let end = computers.serverEnd, end.ok {
                Label(end.words, systemImage: "checkmark.circle.fill")
                    .font(.system(size: 13)).foregroundStyle(.primary, Theme.good).fixedSize(horizontal: false, vertical: true)
            } else {
                Text("Type the login you use for it with SSH. Trace Engine is installed there if it needs to be, and the server then works with this Mac and shares its apps and storage with it.")
                    .font(.system(size: 12.5)).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                TextField("Server", text: $computers.serverAddress, prompt: Text("you@server"))
                    .labelsHidden().textFieldStyle(.roundedBorder).disabled(computers.serverStep != nil)
                    .onSubmit { computers.addServer() }
                if let step = computers.serverStep {
                    HStack(spacing: 8) {
                        ProgressView().controlSize(.small)
                        Text(step).font(.system(size: 12.5)).foregroundStyle(.secondary)
                    }
                }
                if let end = computers.serverEnd {
                    Text(end.words).font(.system(size: 12)).foregroundStyle(.orange)
                        .textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                }
            }
            HStack {
                Spacer()
                if computers.serverEnd?.ok == true {
                    Button("Done") { computers.endServer() }.keyboardShortcut(.defaultAction)
                } else {
                    Button("Cancel") { computers.endServer() }.keyboardShortcut(.cancelAction)
                    Button("Add") { computers.addServer() }.keyboardShortcut(.defaultAction)
                        .disabled(computers.serverStep != nil || computers.serverAddress.trimmingCharacters(in: .whitespaces).isEmpty)
                }
            }
        }
        .padding(20).frame(width: 400)
    }
}

/// The sheet with sample data, for the preview tool.
@MainActor
public func serverPreview(step: String? = nil, end: (Bool, String)? = nil) -> some View {
    let c = ComputersController(client: AdminClient(folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent"))))
    c.sampleServer(step, end)
    return ServerSheet(computers: c)
}

private struct JoinSheet: View {
    @Bindable var computers: ComputersController

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Wait to Be Connected").font(.system(size: 15, weight: .semibold))
            switch computers.joinStep {
            case .waiting:
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("On one of your other computers, open Settings › Computers and press Connect beside this one.")
                        .font(.system(size: 12.5)).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if let more = Edition.current.joinWaiting?(computers) { more }
            case .expected:
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Joining…").font(.system(size: 12.5)).foregroundStyle(.secondary)
                }
            case let .match(from, code):
                codeBox(code)
                Text("Does \(Text(from).bold()) show this code?")
                    .font(.system(size: 13)).fixedSize(horizontal: false, vertical: true)
            case let .finishing(from):
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Waiting for \(from) to finish…").font(.system(size: 12.5)).foregroundStyle(.secondary)
                }
            case let .joined(from):
                Label("Joined. \(from) and this Mac are now working together.", systemImage: "checkmark.circle.fill")
                    .font(.system(size: 13)).foregroundStyle(.primary, Theme.good)
                    .fixedSize(horizontal: false, vertical: true)
            case .stopped:
                if let message = computers.pool.flatMap({ Edition.current.joinStopped?($0) }), !message.isEmpty {
                    Text(message).font(.system(size: 12.5)).foregroundStyle(.orange)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    Text("This Mac stopped waiting. Close this and choose Wait to Be Connected again.")
                        .font(.system(size: 12.5)).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            if let err = computers.joinError {
                Text(err).font(.system(size: 12)).foregroundStyle(.orange).fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 10) {
                Spacer()
                switch computers.joinStep {
                case let .match(_, code):
                    Button("Cancel") { computers.endJoin() }.controlSize(.large)
                    Button("No") { computers.rejectCode() }
                        .keyboardShortcut(.cancelAction).controlSize(.large)
                    Button("Yes, It Matches") { computers.confirmCode(code) }
                        .buttonStyle(.borderedProminent).controlSize(.large)
                case .joined:
                    Button("Done") { computers.endJoin() }
                        .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
                case .stopped:
                    Button("Close") { computers.endJoin() }.keyboardShortcut(.cancelAction).controlSize(.large)
                default:
                    Button("Cancel") { computers.endJoin() }.keyboardShortcut(.cancelAction).controlSize(.large)
                }
            }
        }
        .padding(20)
        .frame(width: 380)
    }
}

private struct PhoneSheet: View {
    @Bindable var computers: ComputersController

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Add a Phone or Laptop").font(.system(size: 15, weight: .semibold))
            switch computers.phoneStep {
            case let .scan(link):
                VStack(spacing: 10) {
                    if let image = computers.qr(for: link) {
                        Image(decorative: image, scale: 1)
                            .interpolation(.none)
                            .resizable()
                            .frame(width: 220, height: 220)
                            .background(Color.white, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    Text("Scan this with Trace Chat on your phone.").font(.system(size: 13))
                    Text("This code works once, for 5 minutes.").font(.system(size: 12)).foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity)
            case .noAddress:
                Text("Connect this computer to Wi-Fi to add a phone or laptop.")
                    .font(.system(size: 13)).fixedSize(horizontal: false, vertical: true)
            case let .check(name, code):
                Text("Check that \(Text(name).bold()) shows \(Text(code).bold()).")
                    .font(.system(size: 13)).fixedSize(horizontal: false, vertical: true)
                codeBox(code)
            case let .allowing(name, code):
                Text("Check that \(Text(name).bold()) shows \(Text(code).bold()).")
                    .font(.system(size: 13)).fixedSize(horizontal: false, vertical: true)
                codeBox(code)
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Waiting for \(name)…").font(.system(size: 12.5)).foregroundStyle(.secondary)
                }
            case let .done(name):
                Label("\(name) is connected. It can ask any of your computers that are awake.", systemImage: "checkmark.circle.fill")
                    .font(.system(size: 13)).foregroundStyle(.primary, Theme.good)
                    .fixedSize(horizontal: false, vertical: true)
            case .stopped:
                Text("This code stopped working. Close this and choose Add a Phone or Laptop again.")
                    .font(.system(size: 12.5)).foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            case .waiting:
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Getting a code ready…").font(.system(size: 12.5)).foregroundStyle(.secondary)
                }
            }
            if let err = computers.phoneError {
                Text(err).font(.system(size: 12)).foregroundStyle(.orange).fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 10) {
                switch computers.phoneStep {
                case .scan:
                    Button(computers.copied ? "Copied" : "Copy Link") { computers.copyLink() }.controlSize(.large)
                    Spacer()
                    Button("Cancel") { computers.endPhone() }.keyboardShortcut(.cancelAction).controlSize(.large)
                case let .check(_, code), let .allowing(_, code):
                    Spacer()
                    // Return never allows a code: only a click does.
                    Button("Doesn't Match") { computers.rejectPhone() }
                        .keyboardShortcut(.cancelAction).controlSize(.large)
                    Button("Allow") { computers.allowPhone(code) }
                        .buttonStyle(.borderedProminent).controlSize(.large)
                        .disabled({ if case .allowing = computers.phoneStep { true } else { false } }())
                case .done:
                    Spacer()
                    Button("Done") { computers.endPhone() }
                        .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
                case .stopped, .noAddress:
                    Spacer()
                    Button("Close") { computers.endPhone() }.keyboardShortcut(.cancelAction).controlSize(.large)
                case .waiting:
                    Spacer()
                    Button("Cancel") { computers.endPhone() }.keyboardShortcut(.cancelAction).controlSize(.large)
                }
            }
        }
        .padding(20)
        .frame(width: 380)
    }
}

@MainActor
private func codeBox(_ code: String) -> some View {
    Text(code)
        .font(.system(size: 26, weight: .semibold, design: .monospaced))
        .frame(maxWidth: .infinity)
        .padding(.vertical, 12)
        .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Theme.rule))
        .textSelection(.enabled)
}

/// The Computers tab with sample data, for the preview tool.
@MainActor
public func computersPreview(_ pool: PoolState, _ around: Around, jobs: [Job] = []) -> some View {
    let c = ComputersController(client: AdminClient(folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent"))))
    c.sample(pool, around)
    return ComputersTab(computers: c, jobs: jobs)
}

/// The computers on this network, in Settings and in setup.
struct NetworkSection: View {
    let computers: ComputersController
    private var edition: Edition { Edition.current }

    /// Every computer on this network, ready to connect with one click, or
    /// what an edition shows in its place.
    @ViewBuilder var body: some View {
        if let own = edition.addButtons?(computers) {
            own
        } else {
            Section {
                ForEach(computers.around.computers) { c in
                    HStack(spacing: 10) {
                        Image(systemName: computerSymbol(c.name)).foregroundStyle(Color.accentColor).frame(width: 24)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(c.name)
                            Text("Ready to connect").font(.caption).foregroundStyle(.secondary)
                        }
                        Spacer()
                        Button("Connect") { computers.choose(c) }
                            .buttonStyle(.borderedProminent).controlSize(.small)
                            .disabled(computers.choosing != nil)
                    }
                }
                ForEach(computers.around.others) { c in
                    HStack(spacing: 10) {
                        Image(systemName: computerSymbol(c.name)).foregroundStyle(.tertiary).frame(width: 24)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(c.name).foregroundStyle(.secondary)
                            Text("Open Trace Engine on it to connect").font(.caption).foregroundStyle(.tertiary)
                        }
                        Spacer()
                    }
                }
                if computers.around.computers.isEmpty {
                    HStack(spacing: 10) {
                        ProgressView().controlSize(.small).frame(width: 24)
                        Text(computers.looked
                             ? "Open Trace Engine on another computer on this Wi-Fi and it appears here."
                             : "Looking around your network…")
                            .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                    }
                }
                HStack {
                    VStack(alignment: .leading, spacing: 1) {
                        Text("Linux server")
                        Text("Added from here. There’s nothing to do on the server.").font(.caption).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Add a Server…") { computers.showServer = true }.controlSize(.small)
                }
                if let pool = computers.pool {
                    Toggle(isOn: Binding(get: { pool.findable }, set: { computers.setFindable($0) })) {
                        VStack(alignment: .leading, spacing: 1) {
                            Text("Let other computers find this Mac")
                            Text("They see its name while Trace Engine is open. Connecting always asks you first.")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    // The older way: this Mac waits by itself for a while.
                    if !pool.findable || edition.joinWaiting != nil {
                        HStack {
                            Button("Wait to Be Connected…") { computers.beginJoin() }
                            Spacer()
                        }
                    }
                }
                if let more = edition.afterAdd?(computers) { more }
            } header: {
                Text("On your network")
            }
        }
    }
}


/// Setup's own step for connecting computers: the same live list.
enum TraceEngineSite { static let download = URL(string: "https://github.com/YourTraceApps/trace-engine/releases/latest")! }

struct SetupComputers: View {
    @Bindable var computers: ComputersController

    var body: some View {
        Form {
            if let pool = computers.pool, !pool.members.isEmpty {
                Section("Working with this Mac") {
                    ForEach(pool.members) { m in
                        Label(m.name, systemImage: "checkmark.circle.fill").foregroundStyle(.green)
                    }
                }
            }
            NetworkSection(computers: computers)
            if edition.addButtons == nil {
                Section {
                    LabeledContent {
                        ShareLink("Send Link…", item: TraceEngineSite.download).controlSize(.small)
                    } label: {
                        Text("Trace Engine isn’t on it yet?")
                        Text("AirDrop or send it the download. Open Trace Engine there, and it appears above.").font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
        }
        .formStyle(.grouped)
        .task { await computers.poll() }
        .task { await computers.pollAround() }
        .sheet(isPresented: $computers.showAdd, onDismiss: { computers.cancelAdd() }) { ConnectSheet(computers: computers) }
        .sheet(isPresented: $computers.showServer, onDismiss: { computers.endServer() }) { ServerSheet(computers: computers) }
        .sheet(isPresented: $computers.showJoin, onDismiss: { computers.endJoin() }) { JoinSheet(computers: computers) }
    }

    private var edition: Edition { Edition.current }
}

/// Setup's computers step with sample data, for the preview tool.
@MainActor
public func setupComputersPreview(_ pool: PoolState, _ around: Around) -> AnyView {
    let c = ComputersController(client: AdminClient(folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent"))))
    c.sample(pool, around)
    return AnyView(SetupComputers(computers: c))
}

/// Setup's apps step: what can move to the computer just connected,
/// and its storage.
struct SetupApps: View {
    @Bindable var apps: AppsController
    @Bindable var computers: ComputersController

    var body: some View {
        AppsTab(apps: apps, setup: AnyView(storage))
    }

    @ViewBuilder private var storage: some View {
        let open = (computers.pool?.members ?? []).filter { $0.status?.away == false }
        if !open.isEmpty {
            Section {
                ForEach(open) { m in
                    HStack(spacing: 10) {
                        Image(systemName: "externaldrive").foregroundStyle(.secondary).frame(width: 28)
                        VStack(alignment: .leading, spacing: 1) {
                            Text("\(m.name)’s storage")
                            if let free = m.status?.freeDiskGB, free >= 1 { Text("\(Int(free).formatted()) GB free").font(.caption).foregroundStyle(.secondary) }
                        }
                        Spacer()
                        if computers.openingDrive == m.id { ProgressView().controlSize(.small) }
                        Button("Open in Finder") { computers.openDrive(m.id, m.name) }.controlSize(.small).disabled(computers.openingDrive != nil)
                    }
                }
                if let err = computers.storageError { Text(err).font(.caption).foregroundStyle(.orange) }
            } header: { Text("Keep files there") }
        }
    }
}

/// Setup's apps step with sample data, for the preview tool.
@MainActor
public func setupAppsPreview(_ pool: PoolState) -> AnyView {
    let c = ComputersController(client: AdminClient(folder: StateFolder(url: URL(fileURLWithPath: "/nonexistent"))))
    c.sample(pool, Around())
    return AnyView(SetupApps(apps: sampleApps(), computers: c))
}
