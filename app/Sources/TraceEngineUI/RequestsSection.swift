import SwiftUI
import TraceEngineCore

/// What the person's apps asked lately, on the AI Models page. Click one to
/// read all of it.
public struct RequestsSection: View {
    let requests: [RecentRequest]
    let clear: () -> Void
    @State private var all = false
    @State private var open: Int?

    public init(requests: [RecentRequest], clear: @escaping () -> Void) {
        self.requests = requests
        self.clear = clear
    }

    public var body: some View {
        Section {
            if requests.isEmpty {
                Text("What your apps ask shows up here.").foregroundStyle(.secondary)
            }
            ForEach(all ? requests : Array(requests.prefix(5))) { r in row(r) }
            if requests.count > 5 {
                Button(all ? "Show Fewer" : "Show All \(requests.count)") { all.toggle() }.buttonStyle(.link)
            }
        } header: {
            HStack {
                Text("Recent requests")
                Spacer()
                if !requests.isEmpty { Button("Clear", action: clear).controlSize(.small) }
            }
        } footer: {
            Text("Kept only until Trace Engine closes, and never saved. What phones ask isn't shown.")
                .font(.caption).foregroundStyle(.secondary)
        }
    }

    private func row(_ r: RecentRequest) -> some View {
        let isOpen = open == r.id
        return HStack(alignment: .top, spacing: 10) {
            AppIcon(name: r.app).frame(width: 24, height: 24)
            VStack(alignment: .leading, spacing: 3) {
                Group {
                    if r.hidden { Text("Asked from a phone").foregroundStyle(.secondary) }
                    else if r.question.isEmpty { Text("No words, such as a picture").foregroundStyle(.secondary) }
                    else if isOpen { Text(r.question).textSelection(.enabled) }
                    else { Text(r.question.replacingOccurrences(of: "\n", with: " ")).lineLimit(2) }
                }
                .fixedSize(horizontal: false, vertical: true)
                Text(detail(r)).font(.caption).foregroundStyle(.secondary).lineLimit(isOpen ? nil : 1).truncationMode(.middle)
            }
            Spacer(minLength: 8)
            Text(r.at, style: .time).font(.caption).foregroundStyle(.secondary).monospacedDigit()
        }
        .contentShape(Rectangle())
        .onTapGesture { open = isOpen ? nil : r.id }
        .accessibilityAddTraits(.isButton)
    }

    private func detail(_ r: RecentRequest) -> String {
        ([r.app, r.model == "default" ? "model in use" : r.model, r.by == "Online" ? "answered online" : "answered by \(r.by == "This computer" ? "this Mac" : r.by)"] + (r.times > 1 ? ["\(r.times) times"] : []))
            .joined(separator: " · ")
    }
}
