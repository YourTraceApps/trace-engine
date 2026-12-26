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
    }

    private let client: AdminClient
    public private(set) var pool: PoolState?
    private(set) var nearby: [NearbyComputer] = []
    private(set) var addStep: AddStep = .choosing
    private(set) var addError: String?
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

    /// Looks for computers waiting to be added, while the Add sheet shows them.
    func pollNearby() async {
        while !Task.isCancelled {
            if addStep == .choosing, let list = try? await client.nearby() { nearby = list }
            try? await Task.sleep(for: .seconds(1))
        }
    }

    // MARK: Adding a computer

    func beginAdd() {
        addStep = .choosing
        addError = nil
        nearby = []
        showAdd = true
    }

    /// One hello at a time: a second choice while one runs is ignored.
    func choose(_ computer: NearbyComputer) {
        guard choosing == nil, addStep == .choosing else { return }
        addError = nil
        choosing = computer
        helloTask = Task {
            defer { if !Task.isCancelled { choosing = nil } } // cancelAdd clears it itself
            do {
                let code = try await client.hello(computer.id)
                if Task.isCancelled { return }
                addStep = .check(computer, code: code)
            } catch is CancellationError {
            } catch {
                if Task.isCancelled { return }
                addError = Self.words(error)
            }
        }
    }

    func approve() {
        guard case let .check(computer, code) = addStep else { return }
        addStep = .approving(computer, code: code)
        addError = nil
        approveTask = Task {
            do {
                try await client.approveComputer(computer.id)
                showAdd = false
            } catch is CancellationError {
            } catch {
                if Task.isCancelled { return }
                addError = Self.words(error)
                addStep = .choosing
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

    // MARK: What this Mac shares

    /// Saves at once; the tab then shows what the gateway now says.
    func setRules(share: Bool? = nil, onlyIdle: Bool? = nil, notOnBattery: Bool? = nil, maxMemoryPct: Int? = nil) {
        Task {
            do {
                try await client.setRules(share: share, onlyIdle: onlyIdle, notOnBattery: notOnBattery,
                                          maxMemoryPct: maxMemoryPct)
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

    private var edition: Edition { Edition.current }
    /// False when computers are not removed here.
    private var removable: Bool { computers.pool.map { edition.removable?($0) ?? true } ?? true }

    var body: some View {
        Form {
            if let top = edition.computersTop?(computers) { top }
            Section {
                row("This Mac", detail: [computers.pool?.selfComputer.name, computers.pool?.selfComputer.hardware]
                    .compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · "), remove: nil)
                ForEach(computers.pool?.members ?? []) { member in
                    row(member.name, detail: member.status?.hardware, status: Self.status(member),
                        remove: removable ? { computers.remove(member) } : nil)
                }
                if computers.pool?.members.isEmpty ?? true {
                    Text("Use your other computers too.").foregroundStyle(.secondary)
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
            } header: {
                Text("Your computers")
            }
            if let pool = computers.pool, !pool.members.isEmpty {
                sharesSection(pool)
            }
            phonesSection
            addSection
        }
        .formStyle(.grouped)
        .task { await computers.poll() }
        .sheet(isPresented: $computers.showAdd, onDismiss: { computers.cancelAdd() }) {
            AddComputerSheet(computers: computers)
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
        .sheet(isPresented: $computers.showJoin, onDismiss: { computers.endJoin() }) {
            JoinSheet(computers: computers)
        }
    }

    /// The add buttons, or what an edition shows in their place.
    @ViewBuilder private var addSection: some View {
        if let own = edition.addButtons?(computers) {
            own
        } else {
            Section {
                HStack {
                    Button("Add a Computer…") { computers.beginAdd() }
                    Button("Join Your Other Computers…") { computers.beginJoin() }
                    Spacer()
                }
                if let more = edition.afterAdd?(computers) { more }
            }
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

    /// "Ready" or "Away", plus "Answering" while it is busy; or why it isn't
    /// taking work, and its download.
    private static func status(_ member: PoolState.Member) -> String? {
        member.status?.stateText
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
            Picker("Use at most", selection: Binding(get: { pool.rules.maxMemoryPct }, set: { computers.setRules(maxMemoryPct: $0) })) {
                ForEach([25, 50, 75, 90], id: \.self) { Text("\($0)% of memory").tag($0) }
            }
            Toggle(isOn: Binding(get: { pool.jobs }, set: { computers.setJobs($0) })) {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Run jobs for your other computers")
                    Text("They can give this Mac programs to run. Each runs sealed off: it can't see your files or the network.")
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

    private func row(_ title: String, detail: String?, status: String? = nil, remove: (() -> Void)?) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "desktopcomputer").foregroundStyle(.secondary).frame(width: 24)
            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                if let detail, !detail.isEmpty {
                    Text(detail).font(.caption).foregroundStyle(.secondary)
                }
            }
            Spacer()
            if let status {
                Text(status).font(.caption).foregroundStyle(.secondary)
            }
            if let remove {
                Button("Remove", role: .destructive, action: remove).controlSize(.small)
            }
        }
    }
}

private struct AddComputerSheet: View {
    @Bindable var computers: ComputersController

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            switch computers.addStep {
            case .choosing:
                Text("Add a Computer").font(.system(size: 15, weight: .semibold))
                if computers.nearby.isEmpty {
                    HStack(spacing: 8) {
                        ProgressView().controlSize(.small)
                        Text("Looking for computers that are waiting. On the other computer, open Settings › Computers and choose Join Your Other Computers.")
                            .font(.system(size: 12.5)).foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                } else {
                    VStack(spacing: 0) {
                        ForEach(computers.nearby) { c in
                            Button { computers.choose(c) } label: {
                                HStack {
                                    Image(systemName: "desktopcomputer").foregroundStyle(.secondary)
                                    Text(c.name)
                                    Spacer()
                                    Image(systemName: "chevron.right").font(.caption).foregroundStyle(.tertiary)
                                }
                                .padding(.vertical, 8).padding(.horizontal, 10)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .disabled(computers.choosing != nil)
                            if c.id != computers.nearby.last?.id { Divider() }
                        }
                    }
                    .background(Theme.surface, in: RoundedRectangle(cornerRadius: Theme.radiusSmall, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: Theme.radiusSmall, style: .continuous).strokeBorder(Theme.rule))
                    if let c = computers.choosing {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text("Asking \(c.name) for a code…")
                                .font(.system(size: 12.5)).foregroundStyle(.secondary)
                        }
                    }
                }
            case let .check(computer, code):
                Text("Check that \(Text(computer.name).bold()) shows \(Text(code).bold()).")
                    .font(.system(size: 13)).fixedSize(horizontal: false, vertical: true)
                codeBox(code)
            case let .approving(computer, code):
                Text("Check that \(Text(computer.name).bold()) shows \(Text(code).bold()).")
                    .font(.system(size: 13)).fixedSize(horizontal: false, vertical: true)
                codeBox(code)
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Waiting for \(computer.name) to confirm…").font(.system(size: 12.5)).foregroundStyle(.secondary)
                }
            }
            if let err = computers.addError {
                Text(err).font(.system(size: 12)).foregroundStyle(.orange).fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 10) {
                Spacer()
                Button("Cancel") { computers.cancelAdd() }
                    .keyboardShortcut(.cancelAction).controlSize(.large)
                if case .check = computers.addStep {
                    Button("Approve") { computers.approve() }
                        .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
                }
            }
        }
        .padding(20)
        .frame(width: 380)
        .task { await computers.pollNearby() }
    }
}

private struct JoinSheet: View {
    @Bindable var computers: ComputersController

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Join Your Other Computers").font(.system(size: 15, weight: .semibold))
            switch computers.joinStep {
            case .waiting:
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("On one of your other computers, open Settings › Computers and choose Add a Computer.")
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
                    Text("This Mac stopped waiting. Close this and choose Join Your Other Computers again.")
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
