import SwiftUI
import TraceEngineCore

/// Changing an online service after it is set up: its name, key and
/// address, and which of its models apps may ask for, in order.
public struct OnlineEditView: View {
    @State private var draft: ModelsContent.Online
    @State private var newKey = ""
    @State private var find = ""
    @State private var offered: [String]?
    @State private var saving = false
    @State private var error: String?
    let offers: @MainActor (ModelsContent.Online) async -> [String]
    let save: @MainActor (ModelsContent.Online, String?) async -> String?
    let done: () -> Void

    public init(online: ModelsContent.Online, offers: @escaping @MainActor (ModelsContent.Online) async -> [String],
                save: @escaping @MainActor (ModelsContent.Online, String?) async -> String?, done: @escaping () -> Void) {
        _draft = State(initialValue: online)
        self.offers = offers
        self.save = save
        self.done = done
    }

    private var typed: String { find.trimmingCharacters(in: .whitespaces) }
    private var matches: [String] {
        (offered ?? []).filter { !draft.models.contains($0) && (typed.isEmpty || $0.localizedCaseInsensitiveContains(typed)) }
    }
    private var ready: Bool {
        !draft.models.isEmpty && !draft.name.trimmingCharacters(in: .whitespaces).isEmpty
            && (!draft.isOther || OnlineService.goodAddress(draft.address))
    }

    public var body: some View {
        VStack(spacing: 0) {
            Form {
                Section {
                    TextField("Name", text: $draft.name)
                    if draft.isOther { TextField("Address", text: $draft.address, prompt: Text("https://…/v1")) }
                    if let through = draft.through {
                        LabeledContent("Signed in", value: through)
                    } else {
                        SecureField("Key", text: $newKey, prompt: Text("Saved. Paste a new one to replace it"))
                    }
                }
                Section {
                    if draft.models.isEmpty { Text("Choose at least one below.").foregroundStyle(.secondary) }
                    ForEach(Array(draft.models.enumerated()), id: \.element) { i, m in
                        HStack(spacing: 8) {
                            Text(ModelsContent.Online.title(m)).lineLimit(1)
                            Spacer()
                            if draft.models.count > 1 {
                                Button { draft.models.swapAt(i, i - 1) } label: { Image(systemName: "chevron.up") }
                                    .disabled(i == 0).help("Move up")
                                Button { draft.models.swapAt(i, i + 1) } label: { Image(systemName: "chevron.down") }
                                    .disabled(i == draft.models.count - 1).help("Move down")
                            }
                            Button { draft.models.remove(at: i) } label: { Image(systemName: "minus.circle") }
                                .foregroundStyle(.secondary).help("Take it off the list")
                        }
                        .buttonStyle(.borderless)
                    }
                } header: {
                    Text("Models your apps can use")
                } footer: {
                    Text("Apps and the menu list them in this order.").font(.caption).foregroundStyle(.secondary)
                }
                Section("Add models") {
                    TextField("Find", text: $find, prompt: Text("Search, or type a model's exact name"))
                        .labelsHidden()
                    if offered == nil {
                        HStack { ProgressView().controlSize(.small); Text("Asking what it offers…").foregroundStyle(.secondary) }
                    }
                    ForEach(matches.prefix(8), id: \.self) { m in addRow(m, ModelsContent.Online.title(m)) }
                    if matches.count > 8 {
                        Text("\(matches.count - 8) more. Search to narrow them down.").font(.caption).foregroundStyle(.secondary)
                    }
                    if !typed.isEmpty, !draft.models.contains(typed), offered?.contains(typed) != true {
                        addRow(typed, "Add “\(typed)”")
                    }
                }
            }
            .formStyle(.grouped)
            HStack(spacing: 10) {
                if saving { ProgressView().controlSize(.small) }
                if let error {
                    Text(error).font(.system(size: 12)).foregroundStyle(.orange).fixedSize(horizontal: false, vertical: true)
                }
                Spacer()
                Button("Cancel", action: done).keyboardShortcut(.cancelAction).controlSize(.large)
                Button("Save", action: commit)
                    .keyboardShortcut(.defaultAction).buttonStyle(.borderedProminent).controlSize(.large)
                    .disabled(!ready || saving)
            }
            .padding(.horizontal, 20).padding(.vertical, 14)
        }
        .frame(width: 460, height: 560)
        .task { offered = await offers(draft) }
    }

    private func addRow(_ m: String, _ title: String) -> some View {
        HStack {
            Text(title).lineLimit(1)
            Spacer()
            Button { draft.models.append(m); if m == typed { find = "" } } label: { Image(systemName: "plus.circle.fill") }
                .buttonStyle(.borderless).foregroundStyle(Color.accentColor).help("Add it")
        }
    }

    private func commit() {
        saving = true
        error = nil
        var o = draft
        o.name = o.name.trimmingCharacters(in: .whitespaces)
        o.address = o.address.trimmingCharacters(in: .whitespaces)
        let key = newKey.trimmingCharacters(in: .whitespacesAndNewlines)
        Task { @MainActor in
            let problem = await save(o, key.isEmpty ? nil : key)
            saving = false
            if let problem { error = problem } else { done() }
        }
    }
}
