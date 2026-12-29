import CoreGraphics
import Foundation
import Network

/// What the two Macs say to each other while one shows an app running on the
/// other. The person's Mac is the viewer; the Mac the app runs on is the host.
public enum Message: Codable, Sendable {
    // Viewer to host.
    case listApps
    /// The size and sharpness a new window should have, before opening one.
    /// `h264` asks for the older kind of video, which every computer can show.
    case screen(width: Double, height: Double, scale: Double, h264: Bool?)
    case open(bundleID: String)
    case pointer(Pointer)
    case scroll(x: Double, y: Double, dx: Double, dy: Double)
    /// `text` is what the key types, for a computer with another layout or
    /// another system; a Mac goes by the code.
    case key(code: UInt16, down: Bool, flags: UInt64, text: String)
    case resize(width: Double, height: Double)
    case close
    case needPicture
    /// Add an app to a Linux computer, by its ID on Flathub.
    case install(String)
    /// Say which apps this computer can add. The answer is `stored`.
    case store
    /// Part of a file of the person's own browser profile, for the same
    /// browser there. `brought` is sent after the last.
    case bring(bundleID: String, name: String, data: Data)
    case brought
    /// Open a web page in the app, once its window is there.
    case visit(String)
    /// The person uses the app from any other here: what it pastes into the
    /// window in front comes back as `typed`. Said before opening it.
    case anywhere
    /// The shortcut for such an app went down, or was let go.
    case talk(Bool)
    // Host to viewer.
    case typed(String)
    /// The app has started or stopped recording. The microphone's sound goes
    /// there as the app's comes back.
    case microphone(Bool)
    case apps([RemoteApp])
    case window(title: String, width: Double, height: Double)
    case problem(String)
    /// Sent every few seconds while an app is being added, and once it is.
    case stored([StoreApp])
    case installing
    case installed
    case closed
    // Both ways.
    case copied(String)
    case ping(Double)
    case pong(Double)
}

public struct RemoteApp: Codable, Sendable, Identifiable, Hashable {
    public let id: String
    public let name: String
    public let icon: Data?
    /// Whether it opens web pages.
    public let web: Bool?
    public init(id: String, name: String, icon: Data?, web: Bool? = nil) { self.id = id; self.name = name; self.icon = icon; self.web = web }
}

/// An app a computer can add.
public struct StoreApp: Codable, Sendable, Identifiable, Hashable {
    public let id: String, name: String, about: String?
    /// Who made it, when the store has checked that it is theirs.
    public let maker: String?
    public init(id: String, name: String, about: String? = nil, maker: String? = nil) { self.id = id; self.name = name; self.about = about; self.maker = maker }
}

/// A pointer event. x and y are shares of the window, 0 to 1 from its top left.
public struct Pointer: Codable, Sendable {
    public enum Kind: String, Codable, Sendable { case move, down, up, drag }
    public let kind: Kind, x: Double, y: Double, button: Int, clicks: Int, flags: UInt64
    public init(kind: Kind, x: Double, y: Double, button: Int, clicks: Int, flags: UInt64) {
        self.kind = kind; self.x = x; self.y = y; self.button = button; self.clicks = clicks; self.flags = flags
    }
}

/// One compressed picture. `setup` holds the decoder's parameter sets and
/// comes with every picture that stands on its own.
public struct Picture: Sendable {
    public enum Codec: UInt8, Sendable { case hevc = 0, h264 = 1 }
    public var codec = Codec.hevc
    public var time: Double
    public var width: Int32
    public var height: Int32
    public var setup: [Data]
    public var data: Data

    func encoded() -> Data {
        var out = Data([codec.rawValue])
        withUnsafeBytes(of: time.bitPattern.bigEndian) { out.append(contentsOf: $0) }
        withUnsafeBytes(of: width.bigEndian) { out.append(contentsOf: $0) }
        withUnsafeBytes(of: height.bigEndian) { out.append(contentsOf: $0) }
        out.append(UInt8(setup.count))
        for s in setup { withUnsafeBytes(of: UInt32(s.count).bigEndian) { out.append(contentsOf: $0) }; out.append(s) }
        out.append(data)
        return out
    }

    init(time: Double, width: Int32, height: Int32, setup: [Data], data: Data) {
        self.time = time; self.width = width; self.height = height; self.setup = setup; self.data = data
    }

    init?(_ raw: Data) {
        var r = Reader(raw)
        guard let c = r.int(UInt8.self), let codec = Codec(rawValue: c), let t = r.int(UInt64.self), let w = r.int(UInt32.self), let h = r.int(UInt32.self), let n = r.int(UInt8.self), n <= 8 else { return nil }
        var sets: [Data] = []
        for _ in 0..<n { guard let c = r.int(UInt32.self), let s = r.take(Int(c)) else { return nil }; sets.append(s) }
        self.init(time: Double(bitPattern: t), width: Int32(bitPattern: w), height: Int32(bitPattern: h), setup: sets, data: r.rest())
        self.codec = codec
    }
}

struct Reader {
    private var d: Data
    init(_ d: Data) { self.d = d }
    mutating func take(_ n: Int) -> Data? { guard n >= 0, d.count >= n else { return nil }; let s = Data(d.prefix(n)); d = d.dropFirst(n); return s }
    mutating func int<T: FixedWidthInteger>(_: T.Type) -> T? { take(MemoryLayout<T>.size).map { $0.reduce(T(0)) { T(truncatingIfNeeded: UInt64($0) << 8) | T($1) } } }
    func rest() -> Data { Data(d) }
}

/// Where this Mac's own Trace Engine answers, and the secret that shows a
/// request comes from this person's own apps.
public struct Engine: Sendable {
    public let port: UInt16, secret: String, host: String
    /// `host` is what the request is addressed to, when that differs.
    public init(port: UInt16, secret: String, host: String? = nil) { self.port = port; self.secret = secret; self.host = host ?? "127.0.0.1:\(port)" }

    /// A connection to an app's window on another computer.
    public func link(to member: String) -> WindowLink { link("/admin/pool/members/\(member)/window") }
    /// A connection left waiting for another computer to use an app here.
    public func waiting() -> WindowLink { link("/admin/pool/windows/host") }

    private func link(_ path: String) -> WindowLink {
        let tcp = NWProtocolTCP.Options(); tcp.noDelay = true
        let ask = "GET \(path) HTTP/1.1\r\nHost: \(host)\r\nX-Admin-Secret: \(secret)\r\nConnection: Upgrade\r\nUpgrade: trace-window/1\r\n\r\n"
        return WindowLink(NWConnection(host: "127.0.0.1", port: .init(rawValue: port)!, using: NWParameters(tls: nil, tcp: tcp)), asking: Data(ask.utf8))
    }

    public struct Member: Decodable, Sendable, Identifiable, Hashable {
        public let id: String, name: String
        /// Its kind, such as "linux/amd64", or "" when it hasn't said.
        public let system: String
        public init(id: String, name: String, system: String = "") { self.id = id; self.name = name; self.system = system }
        private struct Status: Decodable { let system: String? }
        private enum Keys: CodingKey { case id, name, status }
        public init(from d: any Decoder) throws {
            let c = try d.container(keyedBy: Keys.self)
            id = try c.decode(String.self, forKey: .id); name = try c.decode(String.self, forKey: .name)
            system = try c.decodeIfPresent(Status.self, forKey: .status)?.system ?? ""
        }
    }
    /// The person's other computers.
    public func members() async throws -> [Member] {
        struct Pool: Decodable { let members: [Member] }
        var r = URLRequest(url: URL(string: "http://127.0.0.1:\(port)/admin/pool")!)
        r.setValue(secret, forHTTPHeaderField: "X-Admin-Secret"); r.setValue(host, forHTTPHeaderField: "Host")
        return try JSONDecoder().decode(Pool.self, from: await URLSession.shared.data(for: r).0).members
    }
}

/// A connection carrying messages and pictures, each as a length, a kind and
/// the bytes. It goes to this Mac's Trace Engine, which carries it to the other
/// computer over the encrypted connection the two already share.
public final class WindowLink: @unchecked Sendable {
    public var onMessage: (@Sendable (Message) -> Void)?
    public var onPicture: (@Sendable (Picture) -> Void)?
    /// A moment of sound: 48 kHz stereo, 16-bit little-endian samples.
    public var onSound: (@Sendable (Data) -> Void)?
    public var onEnd: (@Sendable () -> Void)?
    public var onReady: (@Sendable () -> Void)?
    static let largest = 32 << 20

    private let connection: NWConnection
    private let queue = DispatchQueue(label: "trace.window.link", qos: .userInteractive)
    private var ended = false
    /// Bytes handed over and not yet sent. The host skips pictures while
    /// this is high, so a slow network shows fewer pictures, not old ones.
    private let lock = NSLock()
    private var waiting = 0
    public var backlog: Int { lock.withLock { waiting } }

    private let asking: Data?
    /// Why Trace Engine wouldn't connect, in words for the person.
    public private(set) var refusal: String?

    /// `asking` is sent first, and its answer read, before anything else.
    init(_ connection: NWConnection, asking: Data? = nil) { self.connection = connection; self.asking = asking }

    public func start() {
        connection.stateUpdateHandler = { [weak self] s in
            switch s {
            case .ready: self?.begin()
            case .failed, .cancelled: self?.end()
            case .waiting: self?.connection.cancel() // nothing is listening
            default: break
            }
        }
        connection.start(queue: queue)
    }

    public func stop() { connection.cancel() }
    public func send(_ m: Message) { if let d = try? JSONEncoder().encode(m) { send(0, d) } }
    public func send(_ p: Picture) { send(1, p.encoded()) }
    public func send(sound: Data) { send(2, Data([0]) + sound) }

    private func send(_ kind: UInt8, _ body: Data) {
        var out = Data(capacity: body.count + 5)
        withUnsafeBytes(of: UInt32(body.count + 1).bigEndian) { out.append(contentsOf: $0) }
        out.append(kind); out.append(body)
        let n = out.count
        lock.withLock { waiting += n }
        connection.send(content: out, completion: .contentProcessed { [weak self] e in
            guard let self else { return }
            lock.withLock { self.waiting -= n }
            if e != nil { self.connection.cancel() }
        })
    }

    private func begin() {
        guard let asking else { onReady?(); receive(); return }
        connection.send(content: asking, completion: .contentProcessed { _ in })
        answer(Data())
    }

    /// Reads the answer's head a byte at a time, so nothing after it is taken.
    private func answer(_ soFar: Data) {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 1) { [weak self] d, _, _, _ in
            guard let self, let d, !d.isEmpty, soFar.count < 8192 else { self?.connection.cancel(); return }
            let head = soFar + d
            guard head.suffix(4) == Data("\r\n\r\n".utf8) else { return self.answer(head) }
            if head.starts(with: Data("HTTP/1.1 101".utf8)) { self.onReady?(); self.receive(); return }
            self.connection.receive(minimumIncompleteLength: 1, maximumLength: 8192) { [weak self] body, _, _, _ in
                struct Why: Decodable { let message: String }
                self?.refusal = body.flatMap { try? JSONDecoder().decode(Why.self, from: $0).message }
                self?.connection.cancel()
            }
        }
    }

    private func receive() {
        connection.receive(minimumIncompleteLength: 4, maximumLength: 4) { [weak self] d, _, _, e in
            guard let self, let d, d.count == 4, e == nil else { self?.connection.cancel(); return }
            let n = Int(d.reduce(UInt32(0)) { ($0 << 8) | UInt32($1) })
            guard n >= 1, n <= Self.largest else { self.connection.cancel(); return }
            self.connection.receive(minimumIncompleteLength: n, maximumLength: n) { [weak self] d, _, _, e in
                guard let self, let d, d.count == n, e == nil else { self?.connection.cancel(); return }
                let body = Data(d.dropFirst())
                switch d.first {
                case 0: if let m = try? JSONDecoder().decode(Message.self, from: body) { self.onMessage?(m) }
                case 1: if let p = Picture(body) { self.onPicture?(p) }
                case 2: if body.first == 0 { self.onSound?(Data(body.dropFirst())) }
                default: break
                }
                self.receive()
            }
        }
    }

    private func end() { guard !ended else { return }; ended = true; onEnd?() }
}
