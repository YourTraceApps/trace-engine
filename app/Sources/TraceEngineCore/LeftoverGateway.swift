import Darwin
import Foundation

extension StateFolder {
    /// Stops a gateway that an earlier copy of the app left running, so a
    /// newer app never works through an older gateway. Only one started by
    /// a Trace Engine app that has since gone is stopped: a gateway run by
    /// hand, or by an app that is still open, is left alone.
    @discardableResult
    public func stopLeftoverGateway(name: String = "Trace Engine.app/Contents/MacOS/gatewayd") -> Bool {
        guard let rf = runFile(), rf.pid > 1, Self.leftOver(rf.pid, name: name) else { return false }
        guard kill(rf.pid, SIGTERM) == 0 else { return false }
        for _ in 0..<50 where kill(rf.pid, 0) == 0 { usleep(100_000) }
        return kill(rf.pid, 0) != 0
    }

    private static func leftOver(_ pid: pid_t, name: String) -> Bool {
        var path = [CChar](repeating: 0, count: 4096)
        guard proc_pidpath(pid, &path, UInt32(path.count)) > 0,
              String(cString: path).hasSuffix("/" + name) else { return false }
        var info = proc_bsdinfo()
        let size = Int32(MemoryLayout<proc_bsdinfo>.size)
        // Its app has gone when the system has taken it over.
        return proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, size) == size && info.pbi_ppid == 1
    }
}
