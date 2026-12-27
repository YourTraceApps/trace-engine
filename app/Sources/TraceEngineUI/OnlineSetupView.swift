import SwiftUI
import TraceEngineCore

/// Setting up online models in two steps: choose a service, paste a key.
/// Trace Engine checks the key and starts with one model; Edit adds more.
public struct OnlineSetupView: View {
    @Binding var service: OnlineService?
    @Binding var key: String
    @Binding var otherAddress: String
    /// Plans already set up: there is only one of each.
    let added: Set<String>
    let checking: Bool
    let error: String?
    let openKeyPage: (URL) -> Void
    let cancel: () -> Void
    let connect: () -> Void
    @State private var showOther = false

    public init(service: Binding<OnlineService?>, key: Binding<String>, otherAddress: Binding<String>,
                added: Set<String> = [], checking: Bool, error: String?, openKeyPage: @escaping (URL) -> Void,
                cancel: @escaping () -> Void, connect: @escaping () -> Void) {
        _service = service
        _key = key
        _otherAddress = otherAddress
        self.added = added
        self.checking = checking
        self.error = error
        self.openKeyPage = openKeyPage
        self.cancel = cancel
        self.connect = connect
    }

    private var ready: Bool {
        guard let service else { return false }
        if service.isPlan { return true }
        guard !key.trimmingCharacters(in: .whitespaces).isEmpty else { return false }
        return service.id != "other" || OnlineService.goodAddress(otherAddress)
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 4) {
                Text("Add an online service")
                    .font(.system(size: 15, weight: .semibold))
                Text("Your questions stay on your own computers. When one needs more, you can send just that question online, with names and numbers taken out first. You approve each one.")
                    .font(.system(size: 12.5))
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            step(1, "Choose a service")
            LazyVGrid(columns: [GridItem(.flexible(), spacing: 10), GridItem(.flexible(), spacing: 10)], spacing: 10) {
                ForEach(OnlineService.all) { s in tile(s) }
            }
            if showOther || service?.id == "other" {
                TextField("Service address", text: $otherAddress, prompt: Text("https://…/v1"))
                    .textFieldStyle(.roundedBorder)
                    .onChange(of: otherAddress) { _, v in service = .other(baseURL: v) }
            } else {
                Button("Another service…") { showOther = true; service = .other(baseURL: otherAddress) }
                    .buttonStyle(.link)
                    .font(.system(size: 12))
            }

            if let service, service.isPlan, let tool = service.tool {
                step(2, "Check \(tool) is signed in")
                Text("Trace Engine asks through the \(tool) on this Mac, using the plan it's signed in to. No key needed. Only you can use it: it isn't shared with other computers.")
                    .font(.system(size: 12.5))
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
            step(2, "Paste your key")
            SecureField("Key", text: $key, prompt: Text("Paste the key from \(service?.name ?? "the service")"))
                .textFieldStyle(.roundedBorder)
                .disabled(service == nil)
            HStack(spacing: 4) {
                if let page = service?.keyPage {
                    Button("Get a key from \(service!.name)") { openKeyPage(page) }
                        .buttonStyle(.link)
                    Image(systemName: "arrow.up.right").font(.system(size: 9)).foregroundStyle(Color.accentColor)
                    Text("· The service bills you for what you use.").foregroundStyle(.secondary)
                } else {
                    Text("The service bills you for what you use.").foregroundStyle(.secondary)
                }
            }
            .font(.system(size: 12))
            }

            if let error {
                Label(error, systemImage: "exclamationmark.circle.fill")
                    .font(.system(size: 12))
                    .foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 10) {
                if checking {
                    ProgressView().controlSize(.small)
                    Text(service?.isPlan == true ? "Checking \(service?.tool ?? "")…" : "Checking the key…")
                        .font(.system(size: 12)).foregroundStyle(.secondary)
                }
                Spacer()
                Button("Cancel", action: cancel)
                    .keyboardShortcut(.cancelAction)
                    .controlSize(.large)
                Button("Connect", action: connect)
                    .keyboardShortcut(.defaultAction)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
                    .disabled(!ready || checking)
            }
        }
        .padding(20)
        .frame(width: 460)
    }

    private func step(_ n: Int, _ title: String) -> some View {
        HStack(spacing: 8) {
            Text("\(n)")
                .font(.system(size: 11, weight: .bold))
                .foregroundStyle(.white)
                .frame(width: 18, height: 18)
                .background(Color.accentColor, in: Circle())
            Text(title).font(.system(size: 13, weight: .semibold))
        }
    }

    private func tile(_ s: OnlineService) -> some View {
        let on = service?.id == s.id
        let have = added.contains(s.id)
        return Button {
            service = s
            showOther = false
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                Text(s.name).font(.system(size: 13, weight: .semibold))
                Text(have ? "Added" : s.blurb).font(.system(size: 11.5)).foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .background(on ? Color.accentColor.opacity(0.12) : Color.primary.opacity(0.04),
                        in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(on ? Color.accentColor : Color(nsColor: .separatorColor), lineWidth: on ? 1.5 : 1))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(have)
        .opacity(have ? 0.5 : 1)
    }
}
