import CryptoKit
import Foundation

/// Gives a program the plain signature a compiler gives what it makes on this
/// Mac. Each moved app's bundle holds a copy of one of Trace Engine's own
/// programs, and macOS turns away a copy that still has the signature of the
/// bundle it came from. The system's codesign needs Apple's developer tools,
/// which most people don't have.
enum OwnSignature {
    struct NotAProgram: Error {}

    /// The program in `file`, 64-bit and already signed, signed anew as `id`.
    static func replace(in file: Data, id: String) throws -> Data {
        var d = Data(file)
        func u32(_ at: Int) throws -> Int {
            guard at >= 0, at + 4 <= d.count else { throw NotAProgram() }
            return (0..<4).reduce(0) { $0 | Int(d[at + $1]) << (8 * $1) }
        }
        func put(_ v: Int, _ at: Int, _ bytes: Int = 4) { for i in 0..<bytes { d[at + i] = UInt8(truncatingIfNeeded: v >> (8 * i)) } }
        guard try u32(0) == 0xFEED_FACF else { throw NotAProgram() }
        // Where the signature is, the part of the file it ends, and the code.
        var at = 32, signature: Int?, last: Int?, code = 0
        for _ in 0..<(try u32(16)) {
            let kind = try u32(at), size = try u32(at + 4)
            if kind == 0x1D { signature = at }
            if kind == 0x19, at + 72 <= d.count {
                let name = String(decoding: d[(at + 8)..<(at + 24)].prefix { $0 != 0 }, as: UTF8.self)
                if name == "__LINKEDIT" { last = at }
                if name == "__TEXT" { code = try u32(at + 48) }
            }
            guard size >= 8 else { throw NotAProgram() }
            at += size
        }
        guard let signature, let last else { throw NotAProgram() }
        let end = try u32(signature + 8), start = try u32(last + 40)
        guard end <= d.count, end % 16 == 0, start < end else { throw NotAProgram() }

        let page = 4096, pages = (end + page - 1) / page, name = Data(id.utf8) + [0]
        let hashes = 88 + name.count, directory = hashes + pages * 32, whole = 20 + directory
        // The header says how long the signature is, so it is set before
        // the pages are counted.
        let room = (whole + 15) / 16 * 16
        put(room, signature + 12)
        put(end - start + room, last + 48, 8)
        put((end - start + room + 16383) / 16384 * 16384, last + 32, 8)
        d.removeSubrange(end...)

        var s = Data()
        func big(_ v: Int, _ bytes: Int = 4) { for i in (0..<bytes).reversed() { s.append(UInt8(truncatingIfNeeded: v >> (8 * i))) } }
        big(0xFADE_0CC0); big(whole); big(1); big(0); big(20)
        big(0xFADE_0C02); big(directory); big(0x20400)
        big(0x20002) // signed by nobody in particular, as a linker does
        big(hashes); big(88); big(0); big(pages); big(end)
        s.append(contentsOf: [32, 2, 0, 12]) // SHA-256, pages of 4096
        big(0); big(0); big(0); big(0); big(0, 8)
        big(0, 8); big(code, 8); big(1, 8) // the main program's code
        s.append(name)
        for p in 0..<pages { s.append(contentsOf: SHA256.hash(data: d[(p * page)..<min((p + 1) * page, end)])) }
        s.append(Data(count: room - whole))
        return d + s
    }
}
