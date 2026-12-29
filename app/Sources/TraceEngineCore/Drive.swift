import Foundation
import NetFS

/// Where another computer's storage is, from GET /admin/pool/members/{id}/storage.
public struct RemoteDrive: Decodable, Sendable {
    public let url: String
    public let user: String
    public let password: String
}

/// Whether the person's other computers can keep files on this one, and where.
public struct SharedStorage: Decodable, Sendable, Equatable {
    public let on: Bool
    public let folder: String
    public let freeGB: Double
    public init(on: Bool, folder: String, freeGB: Double) { self.on = on; self.folder = folder; self.freeGB = freeGB }
    enum CodingKeys: String, CodingKey { case on, folder, freeGB = "free_gb" }
}

public struct DriveError: Error, Sendable { public let code: Int32 }

extension RemoteDrive {
    /// Opens it as a drive on this Mac, and says where. One that is open
    /// already is only found again.
    public func open() async throws -> URL {
        let drive = self
        return try await Task.detached {
            if let at = drive.mounted() { return at }
            guard let url = URL(string: drive.url) else { throw DriveError(code: EINVAL) }
            var points: Unmanaged<CFArray>?
            let quietly = [kNAUIOptionKey: kNAUIOptionNoUI] as NSMutableDictionary
            let err = NetFSMountURLSync(url as CFURL, nil, drive.user as CFString, drive.password as CFString, quietly, nil, &points)
            guard err == 0, let at = (points?.takeRetainedValue() as? [String])?.first else { throw DriveError(code: err) }
            return URL(fileURLWithPath: at, isDirectory: true)
        }.value
    }

    /// Where it is open now, if it is.
    public func mounted() -> URL? {
        var list: UnsafeMutablePointer<statfs>?
        let n = getmntinfo(&list, MNT_NOWAIT)
        let want = url.removingPercentEncoding.map { $0.hasSuffix("/") ? String($0.dropLast()) : $0 }
        for i in 0..<Int(max(0, n)) {
            guard var fs = list?[i] else { break }
            let from = withUnsafePointer(to: &fs.f_mntfromname) { $0.withMemoryRebound(to: CChar.self, capacity: Int(MAXPATHLEN)) { String(cString: $0) } }
            let plain = from.removingPercentEncoding ?? from
            if (plain.hasSuffix("/") ? String(plain.dropLast()) : plain) == want {
                return URL(fileURLWithPath: withUnsafePointer(to: &fs.f_mntonname) { $0.withMemoryRebound(to: CChar.self, capacity: Int(MAXPATHLEN)) { String(cString: $0) } }, isDirectory: true)
            }
        }
        return nil
    }
}

extension AdminClient {
    public func storage() async throws -> SharedStorage {
        try JSONDecoder().decode(SharedStorage.self, from: await poolCall("GET", "/admin/pool/storage"))
    }
    /// folder "" is the usual one.
    public func setStorage(_ on: Bool, folder: String = "") async throws {
        _ = try await poolCall("PUT", "/admin/pool/storage", body: ["on": on, "folder": folder])
    }
    public func drive(of id: String) async throws -> RemoteDrive {
        try JSONDecoder().decode(RemoteDrive.self, from: await poolCall("GET", "/admin/pool/members/\(id)/storage", timeout: 15))
    }
}
