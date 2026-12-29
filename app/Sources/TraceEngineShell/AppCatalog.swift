import Foundation
import TraceEngineWindows

/// How a Mac app is found among the ones a Linux computer can add. Any app in
/// that computer's store is matched by its name; the lists here are only for
/// ones whose name differs there. The matching is
/// done on this Mac, so no one is told which apps the person has.
enum AppCatalog {
    struct Entry {
        /// Its ID on Flathub, where Linux computers get it.
        let id: String
        /// Made for Intel and AMD processors only.
        var intel = false
    }

    static let apps: [String: Entry] = [
        // Browsers and mail
        "org.mozilla.firefox": .init(id: "org.mozilla.firefox"),
        "com.google.Chrome": .init(id: "com.google.Chrome"),
        "com.brave.Browser": .init(id: "com.brave.Browser"),
        "com.microsoft.edgemac": .init(id: "com.microsoft.Edge", intel: true),
        "org.chromium.Chromium": .init(id: "org.chromium.Chromium"),
        "com.vivaldi.Vivaldi": .init(id: "com.vivaldi.Vivaldi"),
        "com.operasoftware.Opera": .init(id: "com.opera.Opera", intel: true),
        "app.zen-browser.zen": .init(id: "app.zen_browser.zen"),
        "org.mozilla.thunderbird": .init(id: "org.mozilla.Thunderbird", intel: true),
        // Chat and calls
        "com.tinyspeck.slackmacgap": .init(id: "com.slack.Slack", intel: true),
        "com.hnc.Discord": .init(id: "com.discordapp.Discord", intel: true),
        "us.zoom.xos": .init(id: "us.zoom.Zoom", intel: true),
        "org.telegram.desktop": .init(id: "org.telegram.desktop"),
        "org.whispersystems.signal-desktop": .init(id: "org.signal.Signal"),
        "im.riot.app": .init(id: "im.riot.Riot"),
        // Notes, study and office
        "md.obsidian": .init(id: "md.obsidian.Obsidian"),
        "net.ankiweb.dtop": .init(id: "net.ankiweb.Anki"),
        "org.libreoffice.script": .init(id: "org.libreoffice.LibreOffice"),
        "org.zotero.zotero": .init(id: "org.zotero.Zotero"),
        "net.cozic.joplin-desktop": .init(id: "net.cozic.joplin_desktop"),
        "com.electron.logseq": .init(id: "com.logseq.Logseq"),
        "org.standardnotes.standardnotes": .init(id: "org.standardnotes.standardnotes"),
        "net.kovidgoyal.calibre": .init(id: "com.calibre_ebook.calibre"),
        "com.todoist.mac.Todoist": .init(id: "com.todoist.Todoist", intel: true),
        // Making software
        "com.microsoft.VSCode": .init(id: "com.visualstudio.code"),
        "com.vscodium": .init(id: "com.vscodium.codium"),
        "com.jetbrains.intellij.ce": .init(id: "com.jetbrains.IntelliJ-IDEA-Community"),
        "com.jetbrains.pycharm.ce": .init(id: "com.jetbrains.PyCharm-Community"),
        "com.jetbrains.WebStorm": .init(id: "com.jetbrains.WebStorm"),
        "com.google.android.studio": .init(id: "com.google.AndroidStudio", intel: true),
        "com.postmanlabs.mac": .init(id: "com.getpostman.Postman"),
        "com.insomnia.app": .init(id: "rest.insomnia.Insomnia", intel: true),
        "com.usebruno.app": .init(id: "com.usebruno.Bruno", intel: true),
        "org.jkiss.dbeaver.core.product": .init(id: "io.dbeaver.DBeaverCommunity"),
        "net.sourceforge.sqlitebrowser": .init(id: "org.sqlitebrowser.sqlitebrowser"),
        "com.github.GitHubClient": .init(id: "io.github.shiftey.Desktop"),
        "com.axosoft.gitkraken": .init(id: "com.axosoft.GitKraken"),
        "org.wireshark.Wireshark": .init(id: "org.wireshark.Wireshark"),
        // Music, pictures and video
        "com.spotify.client": .init(id: "com.spotify.Client", intel: true),
        "org.videolan.vlc": .init(id: "org.videolan.VLC"),
        "org.audacityteam.audacity": .init(id: "org.audacityteam.Audacity"),
        "org.gimp.gimp": .init(id: "org.gimp.GIMP"),
        "org.gimp.gimp-2.10": .init(id: "org.gimp.GIMP"),
        "org.inkscape.Inkscape": .init(id: "org.inkscape.Inkscape"),
        "org.kde.krita": .init(id: "org.kde.krita"),
        "org.darktable": .init(id: "org.darktable.Darktable"),
        "org.musescore.MuseScore": .init(id: "org.musescore.MuseScore"),
        "fr.handbrake.HandBrake": .init(id: "fr.handbrake.ghb", intel: true),
        "com.obsproject.obs-studio": .init(id: "com.obsproject.Studio", intel: true),
        "org.blenderfoundation.blender": .init(id: "org.blender.Blender", intel: true),
        "org.freecadweb.FreeCAD": .init(id: "org.freecad.FreeCAD"),
        "org.kicad.kicad": .init(id: "org.kicad.KiCad"),
        "org.openscad.OpenSCAD": .init(id: "org.openscad.OpenSCAD", intel: true),
        // The rest
        "org.qbittorrent.qBittorrent": .init(id: "org.qbittorrent.qBittorrent"),
        "org.m0k.transmission": .init(id: "com.transmissionbt.Transmission"),
        "com.bitwarden.desktop": .init(id: "com.bitwarden.desktop"),
        "org.keepassxc.keepassxc": .init(id: "org.keepassxc.KeePassXC"),
        "org.gnucash.Gnucash": .init(id: "org.gnucash.GnuCash"),
    ]

    /// Apps people make calls with. The other computer has no camera or
    /// microphone of theirs.
    /// Apps used from inside any other, by the key they have in the list. A
    /// shortcut on this Mac reaches them, and what they write is typed here.
    struct Anywhere { let settings: String }
    static let anywhere: [String: Anywhere] = [
        "handy": .init(settings: "com.pais.handy/settings_store.json"),
    ]

    static let calls: Set<String> = ["com.hnc.Discord", "us.zoom.xos", "com.microsoft.teams2"]

    /// What the ID of an app that runs as its web version starts with.
    static let web = "web:"

    /// What a computer can add to run the Mac app, best first: the app from its
    /// own maker, then one of the same name that somebody else may have made. `store` is every app that computer can get, and
    /// empty until it has said.
    static func adds(_ bundleID: String, named name: String, on system: String, from store: [String: [StoreApp]]) -> [StoreApp] {
        guard system.hasPrefix("linux/") else { return [] }
        var out: [StoreApp] = []
        if let e = apps[bundleID], store.isEmpty ? !e.intel || system == "linux/amd64" : store[id(e.id)] != nil { out.append(store[id(e.id)]?.first ?? .init(id: e.id, name: name)) }
        // The same name is the same app, but for plain ones such as Notes and
        // Calendar, which every system has its own of.
        let same = out.isEmpty && !bundleID.hasPrefix("com.apple.") ? store[plain(name)] ?? [] : []
        return out + same.filter { $0.maker != nil } + same.filter { $0.maker == nil }
    }

    /// A computer's apps by plain name and by ID.
    static func index(_ all: [StoreApp]) -> [String: [StoreApp]] {
        var out: [String: [StoreApp]] = [:]
        for a in all { out[plain(a.name), default: []].append(a); out[id(a.id)] = [a] }
        return out
    }
    private static func id(_ s: String) -> String { "id:" + s }
    /// A name without what differs between systems: "Visual Studio Code" and
    /// "visual-studio-code", "Signal" and "Signal Desktop".
    static func plain(_ name: String) -> String {
        var n = name.lowercased()
        for end in [".app", " desktop", " for linux", " for mac", " web browser", " browser", " app"] where n.hasSuffix(end) && n.count > end.count { n.removeLast(end.count) }
        return n.filter { $0.isLetter || $0.isNumber }
    }

    /// Whether a browser can show the site: it needs a name with a dot, and
    /// gets https if it has none.
    static func site(_ typed: String) -> String? {
        let t = typed.trimmingCharacters(in: .whitespaces)
        guard !t.contains(" "), let u = URL(string: t.contains("://") ? t : "https://" + t), u.scheme == "https", let h = u.host(), h.contains("."), !h.hasSuffix("."), u.user == nil else { return nil }
        return u.absoluteString
    }

    /// The Mac app that one from Flathub is the same as.
    static func mac(_ flathub: String) -> [String] { apps.filter { $0.value.id == flathub }.map(\.key) }
}
