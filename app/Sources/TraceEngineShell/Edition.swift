import SwiftUI
import TraceEngineCore

/// What an edition built on this app adds to it. The app asks
/// `Edition.current` at fixed points; every hook is optional, and this
/// package sets none. An edition's executable sets `Edition.current`
/// before it calls `TraceEngineApp.main()`.
@MainActor
public struct Edition {
    public init() {}

    public static var current = Edition()

    /// Called once, as the app starts, with its client and Computers tab.
    public var started: ((AdminClient, ComputersController) -> Void)?
    /// Called as the app quits.
    public var willQuit: (() -> Void)?

    // MARK: Settings › Computers

    /// Sections above "Your computers".
    public var computersTop: ((ComputersController) -> AnyView?)?
    /// False when computers are not removed here.
    public var removable: ((PoolState) -> Bool)?
    /// The name of whoever sets this computer's rules, if not its owner.
    public var rulesSetBy: ((PoolState) -> String?)?
    /// A line under the rules.
    public var rulesNote: ((PoolState) -> String?)?
    /// A section in place of the add buttons; nil for the usual ones.
    public var addButtons: ((ComputersController) -> AnyView?)?
    /// Rows under the add buttons.
    public var afterAdd: ((ComputersController) -> AnyView?)?
    /// The name of whoever adds and removes phones, if not this computer.
    public var phonesManagedBy: ((PoolState) -> String?)?

    // MARK: Join Your Other Computers

    /// More to show while the sheet waits.
    public var joinWaiting: ((ComputersController) -> AnyView?)?
    /// True while the edition is joining in a way of its own.
    public var joining: (() -> Bool)?
    /// Why a wait ended unjoined, in words, if the edition knows.
    public var joinStopped: ((PoolState) -> String?)?
    /// Called when the sheet opens and closes, to clear what was typed.
    public var joinReset: (() -> Void)?
}
