import AppKit
import ApplicationServices
import Carbon.HIToolbox

/// A key combination that works whatever app is in front. macOS gives it to
/// one app at a time, and needs no permission for it.
@MainActor
final class Shortcut {
    private static var all: [UInt32: Shortcut] = [:]
    private static var next: UInt32 = 1
    private static var listening = false
    private let id: UInt32
    private var ref: EventHotKeyRef?
    private var watchers: [Any] = []
    private var down = false
    private let pressed: (Bool) -> Void

    /// `pressed` is called with true when it goes down, and false when it is
    /// let go. It is nil when another app has the combination already.
    init?(key: Int, modifiers: Int, pressed: @escaping (Bool) -> Void) {
        id = Self.next; Self.next += 1
        self.pressed = pressed
        if key == kVK_Function {
            // Not one macOS hands out: it is seen as it changes, in other
            // apps and in this one.
            if let w = NSEvent.addGlobalMonitorForEvents(matching: .flagsChanged, handler: { [weak self] e in self?.fn(e) }) { watchers.append(w) }
            if let w = NSEvent.addLocalMonitorForEvents(matching: .flagsChanged, handler: { [weak self] e in self?.fn(e); return e }) { watchers.append(w) }
            return
        }
        Self.listen()
        guard RegisterEventHotKey(UInt32(key), UInt32(modifiers), EventHotKeyID(signature: 0x54524345, id: id), GetApplicationEventTarget(), OptionBits(kEventHotKeyExclusive), &ref) == noErr else { return nil }
        Self.all[id] = self
    }
    private func fn(_ e: NSEvent) {
        guard e.keyCode == UInt16(kVK_Function) else { return }
        let now = e.modifierFlags.contains(.function)
        if now != down { down = now; pressed(now) }
    }
    func stop() { watchers.forEach(NSEvent.removeMonitor); watchers = []; if let ref { UnregisterEventHotKey(ref) }; ref = nil; Self.all[id] = nil }

    private static func listen() {
        guard !listening else { return }
        listening = true
        let kinds = [EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed)), EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyReleased))]
        InstallEventHandler(GetApplicationEventTarget(), { _, e, _ in
            var id = EventHotKeyID()
            GetEventParameter(e, EventParamName(kEventParamDirectObject), EventParamType(typeEventHotKeyID), nil, MemoryLayout<EventHotKeyID>.size, nil, &id)
            let n = id.id, down = GetEventKind(e) == UInt32(kEventHotKeyPressed)
            MainActor.assumeIsolated { Shortcut.all[n]?.pressed(down) }
            return noErr
        }, kinds.count, kinds, nil, nil)
    }
}

/// Puts text into the app the person is using, as if they pasted it.
@MainActor
enum Typist {
    static var allowed: Bool { AXIsProcessTrusted() }

    /// False when macOS doesn't let this app type. The text is then on the
    /// clipboard, to paste by hand.
    static func type(_ text: String) -> Bool {
        let b = NSPasteboard.general
        let before = (b.pasteboardItems ?? []).map { i in
            let copy = NSPasteboardItem()
            for t in i.types { if let d = i.data(forType: t) { copy.setData(d, forType: t) } }
            return copy
        }
        b.clearContents(); b.setString(text, forType: .string)
        guard allowed else { return false }
        let mine = b.changeCount, from = CGEventSource(stateID: .privateState)
        for down in [true, false] {
            let e = CGEvent(keyboardEventSource: from, virtualKey: CGKeyCode(kVK_ANSI_V), keyDown: down)
            e?.flags = .maskCommand
            e?.post(tap: .cghidEventTap)
        }
        // Afterwards the clipboard is as it was, unless it has changed since.
        Task {
            try? await Task.sleep(for: .milliseconds(600))
            guard b.changeCount == mine else { return }
            b.clearContents(); if !before.isEmpty { b.writeObjects(before) }
        }
        return true
    }
}

/// A combination of keys on this Mac.
struct Combination: Codable, Equatable {
    let key: Int, modifiers: Int, words: String
    var isFn: Bool { key == kVK_Function }

    /// What was pressed, or why it can't be used.
    static func pressed(_ e: NSEvent) -> Result<Combination, Unusable>? {
        if e.type == .flagsChanged {
            guard e.keyCode == UInt16(kVK_Function), e.modifierFlags.contains(.function) else { return nil }
            return .success(.init(key: kVK_Function, modifiers: 0, words: "fn"))
        }
        guard let (_, name) = keys.values.first(where: { $0.0 == Int(e.keyCode) }) else { return .failure(.init(words: "Pick a letter, Space or an F key.")) }
        var mods = 0, signs = ""
        for (flag, bit, sign) in [(NSEvent.ModifierFlags.control, controlKey, "⌃"), (.option, optionKey, "⌥"), (.shift, shiftKey, "⇧"), (.command, cmdKey, "⌘")] where e.modifierFlags.contains(flag) { mods |= bit; signs += sign }
        let f = name.count > 1 && name.hasPrefix("F")
        guard f || mods & ~shiftKey != 0 else { return .failure(.init(words: "Hold ⌘, ⌥ or ⌃ with it.")) }
        // Every app needs these, and text arrives by one of them.
        if mods == cmdKey, "CVXAZQWH".contains(name) || name == "Space" || name == "Tab" { return .failure(.init(words: "\(signs + name) is already used in every app.")) }
        return .success(.init(key: Int(e.keyCode), modifiers: mods, words: signs + name))
    }
    struct Unusable: Error { let words: String }

    private static let keys: [String: (Int, String)] = {
        var k: [String: (Int, String)] = ["space": (kVK_Space, "Space"), "tab": (kVK_Tab, "Tab"), "return": (kVK_Return, "Return"), "enter": (kVK_Return, "Return")]
        let letters = [kVK_ANSI_A, kVK_ANSI_B, kVK_ANSI_C, kVK_ANSI_D, kVK_ANSI_E, kVK_ANSI_F, kVK_ANSI_G, kVK_ANSI_H, kVK_ANSI_I, kVK_ANSI_J, kVK_ANSI_K, kVK_ANSI_L, kVK_ANSI_M, kVK_ANSI_N, kVK_ANSI_O, kVK_ANSI_P, kVK_ANSI_Q, kVK_ANSI_R, kVK_ANSI_S, kVK_ANSI_T, kVK_ANSI_U, kVK_ANSI_V, kVK_ANSI_W, kVK_ANSI_X, kVK_ANSI_Y, kVK_ANSI_Z]
        for (c, code) in zip("abcdefghijklmnopqrstuvwxyz", letters) { k[String(c)] = (code, c.uppercased()) }
        let fs = [kVK_F1, kVK_F2, kVK_F3, kVK_F4, kVK_F5, kVK_F6, kVK_F7, kVK_F8, kVK_F9, kVK_F10, kVK_F11, kVK_F12, kVK_F13, kVK_F14, kVK_F15, kVK_F16, kVK_F17, kVK_F18, kVK_F19]
        for (i, code) in fs.enumerated() { k["f\(i + 1)"] = (code, "F\(i + 1)") }
        return k
    }()

    /// The one the person set in the app on this Mac, so their habit carries
    /// over, else Option and Space.
    @MainActor static func chosen(in settings: String) -> Combination {
        let usual = Combination(key: kVK_Space, modifiers: optionKey, words: "⌥Space")
        guard let d = try? Data(contentsOf: .libraryDirectory.appending(path: "Application Support/" + settings)),
              let all = try? JSONSerialization.jsonObject(with: d) as? [String: Any],
              let bindings = (all["settings"] as? [String: Any] ?? all)["bindings"] as? [String: Any],
              let set = (bindings["transcribe"] as? [String: Any])?["current_binding"] as? String else { return usual }
        // macOS shows that key only to an app that may use Accessibility.
        if ["fn", "function", "globe"].contains(set.lowercased()) { return Typist.allowed ? Combination(key: kVK_Function, modifiers: 0, words: "fn") : usual }
        var mods = 0, found: (Int, String)?
        for part in set.lowercased().split(separator: "+") {
            // Either side of the keyboard will do.
            switch part.replacing("_left", with: "").replacing("_right", with: "") {
            case "option", "alt": mods |= optionKey
            case "command", "cmd", "super": mods |= cmdKey
            case "control", "ctrl": mods |= controlKey
            case "shift": mods |= shiftKey
            case let k: guard found == nil, let f = keys[String(k)] else { return usual }; found = f
            }
        }
        guard let found, mods != 0 || found.1.hasPrefix("F") && found.1.count > 1 else { return usual }
        let signs = [(controlKey, "⌃"), (optionKey, "⌥"), (shiftKey, "⇧"), (cmdKey, "⌘")].filter { mods & $0.0 != 0 }.map(\.1).joined()
        return Combination(key: found.0, modifiers: mods, words: signs + found.1)
    }
}
