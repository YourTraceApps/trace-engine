import AppKit
import CoreText
import SwiftUI

/// The Trace look, taken from the website's stylesheet (`site/src/styles/trace.css`):
/// warm paper, white cards with a soft shadow, sage and rose accents, navy for
/// the one strong action, Newsreader for headings and Archivo for text.
public enum Theme {
    // Native macOS: system colours, so light and dark mode both work.
    public static let bg = Color(nsColor: .windowBackgroundColor)
    public static let surface = Color(nsColor: .controlBackgroundColor)
    public static let ink = Color.primary
    public static let dim = Color.secondary
    public static let faint = Color(nsColor: .tertiaryLabelColor)
    public static let rule = Color(nsColor: .separatorColor)
    public static let navy = Color.accentColor
    public static let navyHover = Color.accentColor.opacity(0.85)
    public static let cream = Color.white
    public static let sage = Color(nsColor: .systemGreen)
    public static let sageTint = Color.accentColor.opacity(0.12)
    public static let sageText = Color.accentColor
    public static let good = Color(nsColor: .systemGreen)
    public static let rose = Color(nsColor: .systemRed)
    public static let roseTint = Color(nsColor: .systemOrange).opacity(0.14)
    public static let roseText = Color(nsColor: .systemOrange)

    public static let radius: CGFloat = 10
    public static let radiusSmall: CGFloat = 7

    /// Headings: the system font, heavier.
    public static func serif(_ size: CGFloat, weight: Font.Weight = .semibold, italic: Bool = false) -> Font {
        .system(size: size, weight: weight == .medium ? .semibold : weight)
    }

    /// Text: the system font.
    public static func sans(_ size: CGFloat, weight: Font.Weight = .regular) -> Font {
        .system(size: size, weight: weight)
    }
}

extension Color {
    init(hex: UInt32) {
        self.init(.sRGB,
                  red: Double((hex >> 16) & 0xFF) / 255,
                  green: Double((hex >> 8) & 0xFF) / 255,
                  blue: Double(hex & 0xFF) / 255)
    }
}

/// A white card with the site's soft shadow.
struct Card<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 0) { content }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: Theme.radius, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: Theme.radius, style: .continuous).strokeBorder(Theme.rule))
    }
}

/// Native push buttons: the default one in the accent colour.
struct TraceButtonStyle: PrimitiveButtonStyle {
    var primary = true

    func makeBody(configuration: Configuration) -> some View {
        if primary {
            Button(role: nil, action: configuration.trigger) { configuration.label }
                .buttonStyle(.borderedProminent).controlSize(.large)
        } else {
            Button(role: nil, action: configuration.trigger) { configuration.label }
                .buttonStyle(.bordered).controlSize(.large)
        }
    }
}

/// Small caps label above a group, as on the site.
struct Eyebrow: View {
    let text: String
    var body: some View {
        Text(text)
            .font(Theme.sans(11, weight: .semibold))
            .foregroundStyle(Theme.dim)
    }
}

/// Images that ship with the app.
public enum Artwork {
    /// The package's resources. In the built app they sit in Contents/Resources,
    /// where SwiftPM's own lookup does not search, so that place is tried first.
    static let resources: Bundle = {
        if let url = Bundle.main.resourceURL?.appendingPathComponent("TraceEngineApp_TraceEngineUI.bundle"),
           let bundle = Bundle(url: url) {
            return bundle
        }
        return Bundle.module
    }()

    static func image(_ name: String) -> NSImage? {
        guard let url = resources.url(forResource: name, withExtension: "png", subdirectory: "Images") else { return nil }
        return NSImage(contentsOf: url)
    }

    /// Trace Engine's own app icon.
    public static var appIcon: NSImage? { image("app-icon") }

    /// The official Trace mark: the cream loop on navy.
    public static var traceMark: NSImage? { image("trace-mark") }

    /// The Trace loop as a single-colour template for the menu bar: the
    /// vector mark with a line heavy enough to sit beside the system icons.
    @MainActor public static var menuBarGlyph: NSImage? {
        let view = TraceMark()
            .stroke(Color.black, style: StrokeStyle(lineWidth: 2.4, lineCap: .round))
            .padding(1)
            .frame(width: 18, height: 18)
        let r = ImageRenderer(content: view)
        r.scale = 2
        guard let cg = r.cgImage else { return nil }
        let img = NSImage(cgImage: cg, size: NSSize(width: 18, height: 18))
        img.isTemplate = true
        return img
    }

    /// Logos of the apps with Connect Trace built in, for when one isn't in
    /// the usual places: run from its source, for example.
    private static let integrated = ["BUA Dive": "bua-dive", "DeepChat": "deepchat", "Row-Bot": "row-bot", "Row-Bot sandbox": "row-bot"]

    nonisolated(unsafe) private static var iconCache: [String: NSImage?] = [:]

    /// The icon of an installed app with this name, if one can be found.
    /// App names are what the app called itself, so this is a best guess for
    /// display only.
    @MainActor public static func appIcon(named full: String) -> NSImage? {
        // "Trace Chat · Anna's iPhone" is Trace Chat's icon.
        let name = full.components(separatedBy: " · ").first ?? full
        if let cached = iconCache[name] { return cached }
        let found = installed(name).map { NSWorkspace.shared.icon(forFile: $0.path) } ?? integrated[name].flatMap { image("apps/" + $0) }
        iconCache[name] = found
        return found
    }

    /// Where a connected app is on this Mac, to open it, or nil when it
    /// can't be found or runs on another device.
    @MainActor public static func appURL(named full: String) -> URL? {
        full.contains(" · ") ? nil : installed(full)
    }

    @MainActor private static func installed(_ name: String) -> URL? {
        // Apps Trace knows by bundle ID, wherever they are installed.
        let known = ["Trace Chat": "com.thomaspeel.tracechat", "Trace Engine": "com.thomaspeel.traceengine"]
        if let id = known[name], let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id) { return url }
        if let url = NSWorkspace.shared.runningApplications.first(where: { $0.localizedName == name })?.bundleURL { return url }
        guard !name.isEmpty, !name.contains("/") else { return nil }
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        return ["/Applications", home + "/Applications", "/System/Applications"]
            .map { URL(fileURLWithPath: $0 + "/" + name + ".app") }
            .first { FileManager.default.fileExists(atPath: $0.path) }
    }

    /// Opens a connected app, or brings it to the front.
    @MainActor public static func openApp(_ url: URL) {
        NSWorkspace.shared.openApplication(at: url, configuration: NSWorkspace.OpenConfiguration())
    }
}
