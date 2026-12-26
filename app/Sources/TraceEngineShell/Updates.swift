import Foundation
import Sparkle

/// Automatic updates through Sparkle. Updates are only offered when the app
/// carries both a feed address and the public key that signs updates
/// (SUFeedURL and SUPublicEDKey in Info.plist, set when a release is built).
/// A development build has neither, so it never checks.
@MainActor
final class Updates {
    private let controller: SPUStandardUpdaterController?

    init() {
        let info = Bundle.main.infoDictionary ?? [:]
        let feed = (info["SUFeedURL"] as? String) ?? ""
        let key = (info["SUPublicEDKey"] as? String) ?? ""
        controller = feed.isEmpty || key.isEmpty ? nil
            : SPUStandardUpdaterController(startingUpdater: true, updaterDelegate: nil, userDriverDelegate: nil)
    }

    /// nil when this build cannot update itself.
    var check: (() -> Void)? {
        guard let controller else { return nil }
        return { controller.checkForUpdates(nil) }
    }
}
