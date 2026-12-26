import AppKit
import SwiftUI
import TraceEngineCore
import TraceEngineUI

// Three visual directions for the menu, to choose between.
// Preview only; none is wired into the app.

struct SampleApp { let name: String; let used: String; let requests: Int; let icon: NSImage? }

@MainActor func sampleApps() -> [SampleApp] {
    [SampleApp(name: "Ledger", used: "Just now", requests: 214, icon: Artwork.appIcon(named: "Ledger")),
     SampleApp(name: "Example chat", used: "9 min ago", requests: 3, icon: nil)]
}

private func appIcon(_ a: SampleApp, size: CGFloat, radius: CGFloat, fallbackBG: Color, fallbackFG: Color) -> some View {
    Group {
        if let i = a.icon {
            Image(nsImage: i).resizable()
        } else {
            Text(String(a.name.prefix(1))).font(.system(size: size * 0.5, weight: .semibold))
                .foregroundStyle(fallbackFG)
                .frame(width: size, height: size)
                .background(fallbackBG, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
        }
    }
    .frame(width: size, height: size)
}

// MARK: A. Native macOS

/// Looks like part of macOS: system font, the Wi-Fi/Bluetooth menu layout,
/// a toggle at the top, plain rows, quiet section headers.
struct DirectionNative: View {
    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text("Trace Engine").font(.system(size: 13, weight: .semibold))
                Spacer()
                Capsule().fill(Color.accentColor).frame(width: 32, height: 19)
                    .overlay(alignment: .trailing) { Circle().fill(.white).frame(width: 16, height: 16).shadow(radius: 1).padding(1.5) }
            }
            .padding(.horizontal, 14).padding(.top, 12).padding(.bottom, 2)
            Text("Running · apps you approve can use this Mac's AI")
                .font(.system(size: 11)).foregroundStyle(.secondary)
                .padding(.horizontal, 14).padding(.bottom, 10)
            Divider().padding(.horizontal, 10)

            header("Model")
            row {
                Image(systemName: "cpu").font(.system(size: 13)).frame(width: 26, height: 26)
                    .background(Color.accentColor.opacity(0.15), in: Circle()).foregroundStyle(Color.accentColor)
                VStack(alignment: .leading, spacing: 1) {
                    Text("gpt-oss:20b").font(.system(size: 13))
                    Text("Loaded · 32K context · 3 more installed").font(.system(size: 11)).foregroundStyle(.secondary)
                }
                Spacer()
                Image(systemName: "chevron.right").font(.system(size: 10, weight: .semibold)).foregroundStyle(.tertiary)
            }
            Divider().padding(.horizontal, 10).padding(.vertical, 4)

            header("Connected Apps")
            ForEach(sampleApps(), id: \.name) { a in
                row {
                    appIcon(a, size: 26, radius: 6, fallbackBG: .gray.opacity(0.2), fallbackFG: .secondary)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(a.name).font(.system(size: 13))
                        Text("Used \(a.used.lowercased())").font(.system(size: 11)).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Image(systemName: "xmark.circle.fill").foregroundStyle(.tertiary)
                }
            }
            Divider().padding(.horizontal, 10).padding(.vertical, 4)
            plain("Settings…")
            plain("Quit Trace Engine", key: "⌘Q")
                .padding(.bottom, 6)
        }
        .frame(width: 300)
        .background(Color(nsColor: .windowBackgroundColor))
        .environment(\.colorScheme, .light)
    }

    private func header(_ t: String) -> some View {
        Text(t).font(.system(size: 11, weight: .semibold)).foregroundStyle(.secondary)
            .padding(.horizontal, 14).padding(.top, 8).padding(.bottom, 4)
    }

    private func row<C: View>(@ViewBuilder _ c: () -> C) -> some View {
        HStack(spacing: 10) { c() }.padding(.horizontal, 14).padding(.vertical, 5)
    }

    private func plain(_ t: String, key: String = "") -> some View {
        HStack { Text(t).font(.system(size: 13)); Spacer(); Text(key).font(.system(size: 12)).foregroundStyle(.tertiary) }
            .padding(.horizontal, 14).padding(.vertical, 4)
    }
}

// MARK: B. Engine console

/// A dark instrument panel: graphite, a live status light, monospaced
/// figures, per-app activity. Feels like a piece of machinery that is on.
struct DirectionConsole: View {
    let bg = Color(red: 0.07, green: 0.08, blue: 0.09)
    let panel = Color(red: 0.11, green: 0.12, blue: 0.14)
    let line = Color.white.opacity(0.08)
    let green = Color(red: 0.42, green: 0.86, blue: 0.56)

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 10) {
                TraceMark().stroke(Color.white, style: StrokeStyle(lineWidth: 2.2, lineCap: .round))
                    .frame(width: 20, height: 20)
                Text("TRACE ENGINE").font(.system(size: 12, weight: .bold, design: .monospaced)).tracking(1.5)
                    .foregroundStyle(.white)
                Spacer()
                HStack(spacing: 6) {
                    Circle().fill(green).frame(width: 7, height: 7).shadow(color: green, radius: 4)
                    Text("LOCAL").font(.system(size: 10.5, weight: .bold, design: .monospaced)).foregroundStyle(green)
                }
            }

            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("gpt-oss:20b").font(.system(size: 15, weight: .semibold, design: .monospaced)).foregroundStyle(.white)
                    Spacer()
                    Text("READY").font(.system(size: 10, weight: .bold, design: .monospaced)).foregroundStyle(green)
                }
                HStack(spacing: 0) {
                    stat("32K", "context")
                    stat("12.9", "GB in memory")
                    stat("31", "tok/s")
                }
            }
            .padding(12)
            .background(panel, in: RoundedRectangle(cornerRadius: 8))
            .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(line))

            VStack(alignment: .leading, spacing: 0) {
                HStack {
                    Text("APPS").font(.system(size: 10.5, weight: .bold, design: .monospaced)).foregroundStyle(.white.opacity(0.45))
                    Spacer()
                    Text("REQUESTS").font(.system(size: 10.5, weight: .bold, design: .monospaced)).foregroundStyle(.white.opacity(0.45))
                }
                .padding(.horizontal, 12).padding(.vertical, 8)
                ForEach(sampleApps(), id: \.name) { a in
                    Rectangle().fill(line).frame(height: 1)
                    HStack(spacing: 10) {
                        appIcon(a, size: 22, radius: 5, fallbackBG: .white.opacity(0.1), fallbackFG: .white.opacity(0.7))
                        VStack(alignment: .leading, spacing: 1) {
                            Text(a.name).font(.system(size: 12.5, weight: .medium)).foregroundStyle(.white)
                            Text(a.used).font(.system(size: 10.5, design: .monospaced)).foregroundStyle(.white.opacity(0.45))
                        }
                        Spacer()
                        Text("\(a.requests)").font(.system(size: 12, weight: .medium, design: .monospaced)).foregroundStyle(.white.opacity(0.8))
                        Image(systemName: "xmark").font(.system(size: 9, weight: .bold)).foregroundStyle(.white.opacity(0.35))
                            .padding(.leading, 6)
                    }
                    .padding(.horizontal, 12).padding(.vertical, 8)
                }
            }
            .background(panel, in: RoundedRectangle(cornerRadius: 8))
            .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(line))

            HStack {
                Text("127.0.0.1:47631").font(.system(size: 10.5, design: .monospaced)).foregroundStyle(.white.opacity(0.35))
                Spacer()
                Text("Settings").font(.system(size: 11.5, weight: .medium)).foregroundStyle(.white.opacity(0.65))
                Text("Quit").font(.system(size: 11.5, weight: .medium)).foregroundStyle(.white.opacity(0.65)).padding(.leading, 12)
            }
        }
        .padding(14)
        .frame(width: 320)
        .background(bg)
    }

    private func stat(_ v: String, _ l: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(v).font(.system(size: 17, weight: .semibold, design: .monospaced)).foregroundStyle(.white)
            Text(l).font(.system(size: 10)).foregroundStyle(.white.opacity(0.45))
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

// MARK: C. Bold brand

/// The Trace navy as the whole surface, a big confident status, cream type,
/// one bright accent. The mark is large; it reads as a product, not a utility.
struct DirectionBold: View {
    let navy = Color(red: 0x0B / 255, green: 0x1F / 255, blue: 0x3A / 255)
    let cream = Color(red: 1, green: 0xF8 / 255, blue: 0xEA / 255)
    let accent = Color(red: 0.98, green: 0.78, blue: 0.42)

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .top) {
                    TraceMark().stroke(cream, style: StrokeStyle(lineWidth: 3.2, lineCap: .round))
                        .frame(width: 34, height: 34)
                    Spacer()
                    Text("ON").font(.system(size: 11, weight: .heavy)).tracking(1)
                        .foregroundStyle(navy).padding(.horizontal, 9).padding(.vertical, 4)
                        .background(accent, in: Capsule())
                }
                VStack(alignment: .leading, spacing: 4) {
                    Text("Your AI is running\non this Mac.").font(.system(size: 24, weight: .bold)).foregroundStyle(cream)
                        .lineSpacing(1)
                    Text("gpt-oss:20b · 2 apps connected").font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(cream.opacity(0.6))
                }
            }
            .padding(18)

            VStack(spacing: 0) {
                ForEach(sampleApps(), id: \.name) { a in
                    HStack(spacing: 12) {
                        appIcon(a, size: 30, radius: 7, fallbackBG: navy.opacity(0.08), fallbackFG: navy)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(a.name).font(.system(size: 14, weight: .semibold)).foregroundStyle(navy)
                            Text("Used \(a.used.lowercased())").font(.system(size: 11.5)).foregroundStyle(navy.opacity(0.5))
                        }
                        Spacer()
                        Text("Remove").font(.system(size: 12, weight: .semibold)).foregroundStyle(navy.opacity(0.45))
                    }
                    .padding(.horizontal, 16).padding(.vertical, 10)
                    if a.name != sampleApps().last?.name { Rectangle().fill(navy.opacity(0.08)).frame(height: 1).padding(.leading, 58) }
                }
            }
            .padding(.vertical, 4)
            .background(cream, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            .padding(.horizontal, 10)

            HStack {
                Text("Settings").font(.system(size: 12, weight: .semibold)).foregroundStyle(cream.opacity(0.7))
                Spacer()
                Text("Quit").font(.system(size: 12, weight: .semibold)).foregroundStyle(cream.opacity(0.7))
            }
            .padding(.horizontal, 18).padding(.vertical, 14)
        }
        .frame(width: 320)
        .background(navy)
    }
}

@MainActor func directionsSheet() -> some View {
    HStack(alignment: .top, spacing: 36) {
        labelled("A · Native macOS", "Feels like part of the system, like the Wi-Fi menu or Tailscale.") {
            DirectionNative().clipShape(RoundedRectangle(cornerRadius: 12)).shadow(radius: 12, y: 6)
        }
        labelled("B · Engine console", "Dark instrument panel. Live figures, monospaced. Machinery that is on.") {
            DirectionConsole().clipShape(RoundedRectangle(cornerRadius: 12)).shadow(radius: 12, y: 6)
        }
        labelled("C · Bold brand", "Trace navy, big type, one bright accent. A product, not a utility.") {
            DirectionBold().clipShape(RoundedRectangle(cornerRadius: 12)).shadow(radius: 12, y: 6)
        }
    }
    .padding(36)
    .background(Color(white: 0.86))
}

@MainActor private func labelled<C: View>(_ t: String, _ s: String, @ViewBuilder _ c: () -> C) -> some View {
    VStack(alignment: .leading, spacing: 14) {
        VStack(alignment: .leading, spacing: 3) {
            Text(t).font(.system(size: 17, weight: .bold))
            Text(s).font(.system(size: 12)).foregroundStyle(.secondary).frame(width: 320, alignment: .leading)
        }
        c()
    }
}
