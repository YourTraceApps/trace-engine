import SwiftUI
import TraceEngineCore

/// The approval window, laid out like a macOS permission alert: the app's
/// icon, a bold question, the code to match, what approving allows, and
/// Deny or Approve.
public struct ApprovalView: View {
    let request: PendingRequest
    let decide: (Bool) -> Void

    public init(request: PendingRequest, decide: @escaping (Bool) -> Void) {
        self.request = request
        self.decide = decide
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(alignment: .top, spacing: 14) {
                icon.frame(width: 56, height: 56)
                VStack(alignment: .leading, spacing: 4) {
                    Text("“\(request.appName)” wants to use Trace Engine")
                        .font(.system(size: 15, weight: .semibold))
                        .fixedSize(horizontal: false, vertical: true)
                    Text("Unverified app. Check it shows the same code before you approve.")
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }

            Text(request.userCode)
                .font(.system(size: 26, weight: .semibold, design: .monospaced))
                .frame(maxWidth: .infinity)
                .padding(.vertical, 12)
                .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color(nsColor: .separatorColor)))
                .textSelection(.enabled)

            VStack(alignment: .leading, spacing: 6) {
                point("checkmark.circle.fill", .green, "Can use your computers: their AI models now, and jobs if you allow them")
                point("lock.fill", .secondary, "Stays on your own computers unless you approve a question for an online model")
                point("eye.slash.fill", .secondary, "Can't see other apps' conversations")
            }

            if request.replaces {
                Label("\(request.appName) is already connected. Approving replaces that connection.",
                      systemImage: "arrow.triangle.2.circlepath")
                    .font(.system(size: 12))
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 10) {
                Spacer()
                Button("Deny") { decide(false) }
                    .keyboardShortcut(.cancelAction)
                    .controlSize(.large)
                Button("Approve") { decide(true) }
                    .keyboardShortcut(.defaultAction)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
            }
        }
        .padding(20)
        .frame(width: 380)
    }

    private func point(_ symbol: String, _ color: Color, _ text: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: symbol).foregroundStyle(color).font(.system(size: 12)).frame(width: 16)
            Text(text).font(.system(size: 12.5))
        }
    }

    @ViewBuilder private var icon: some View {
        if let img = Artwork.appIcon(named: request.appName) {
            Image(nsImage: img).resizable().interpolation(.high)
        } else {
            Image(systemName: "app.dashed").font(.system(size: 40, weight: .light)).foregroundStyle(.secondary)
        }
    }
}
