import AppKit
import CoreMedia
import Foundation
import TraceEngineWindows
import VideoToolbox

/// Opens an app on the first other computer, types into it, and saves what
/// this Mac made of the last picture. Shows no window here.
@MainActor func selfTest(app: String, save: String) async {
    guard let engine = trialEngine(), let member = try? await engine.members().first else { print("FAILED: no other computer"); exit(1) }
    let link = engine.link(to: member.id), unpack = Unpacker(), lock = NSLock()
    nonisolated(unsafe) var session: VTDecompressionSession?, image: CVImageBuffer?, count = 0, at = 0.0, format: CMFormatDescription?
    link.onPicture = { p in
        guard let s = unpack.sample(p), let f = CMSampleBufferGetFormatDescription(s) else { print("a picture could not be read"); return }
        if session == nil || format.map({ !CMFormatDescriptionEqual($0, otherFormatDescription: f) }) == true {
            session = nil; format = f
            VTDecompressionSessionCreate(allocator: nil, formatDescription: f, decoderSpecification: nil, imageBufferAttributes: nil, outputCallback: nil, decompressionSessionOut: &session)
        }
        guard let session else { print("no decoder"); return }
        VTDecompressionSessionDecodeFrame(session, sampleBuffer: s, flags: [._1xRealTimePlayback], infoFlagsOut: nil) { status, _, i, _, _ in
            guard status == noErr, let i else { print("decode failed", status); return }
            lock.withLock { image = i; count += 1; at = now() }
        }
    }
    link.onMessage = { m in
        switch m {
        case .apps(let a): print("apps:", a.map(\.name).joined(separator: ", "))
        case .window(let t, let w, let h): print("window: \(t) \(Int(w))x\(Int(h))")
        case .problem(let p): print("problem:", p)
        case .closed: print("closed")
        default: break
        }
    }
    link.onReady = { link.send(.listApps); link.send(.screen(width: 1000, height: 700, scale: 2, h264: nil)); link.send(.open(bundleID: app)) }
    link.onEnd = { print("ended", link.refusal ?? "") }
    link.start()
    try? await Task.sleep(for: .seconds(4))
    var delays: [Double] = []
    for _ in 0..<25 {
        let before = lock.withLock { count }, start = now()
        link.send(.key(code: 0, down: true, flags: 0, text: "a")); link.send(.key(code: 0, down: false, flags: 0, text: "a"))
        while now() - start < 1 {
            let (c, t) = lock.withLock { (count, at) }
            if c > before { delays.append((t - start) * 1000); break }
            try? await Task.sleep(for: .microseconds(300))
        }
        try? await Task.sleep(for: .milliseconds(130))
    }
    delays.sort()
    if delays.isEmpty { print("FAILED: typing changed nothing") } else { print(String(format: "key to picture on this Mac: %.0f ms typical, %.0f ms slowest, of %d", delays[delays.count / 2], delays.last!, delays.count)) }
    if let i = lock.withLock({ image }) {
        let c = CIImage(cvImageBuffer: i)
        try? CIContext().writePNGRepresentation(of: c, to: URL(filePath: save), format: .RGBA8, colorSpace: CGColorSpace(name: CGColorSpace.sRGB)!)
        print("saved", Int(c.extent.width), "x", Int(c.extent.height))
    }
    link.stop()
}

/// Plays the Mac an app runs on, with a drawn window in place of a real app,
/// so the way from a Mac to another computer can be tried without opening or
/// pressing anything on this one. It shows what it was sent.
@MainActor func standIn() async {
    guard let engine = trialEngine() else { print("FAILED: no Trace Engine"); exit(1) }
    let link = engine.waiting(), encoder = Encoder { link.send($0) }
    nonisolated(unsafe) var typed = "", spot = CGPoint(x: -1, y: -1), size = CGSize(width: 800, height: 500)
    let draw = { @Sendable in
        var b: CVPixelBuffer?
        CVPixelBufferCreate(nil, Int(size.width) & ~1, Int(size.height) & ~1, kCVPixelFormatType_32BGRA, [kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary, &b)
        guard let b else { return }
        CVPixelBufferLockBaseAddress(b, [])
        let h = CVPixelBufferGetHeight(b), c = CGContext(data: CVPixelBufferGetBaseAddress(b), width: CVPixelBufferGetWidth(b), height: h, bitsPerComponent: 8, bytesPerRow: CVPixelBufferGetBytesPerRow(b), space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue)!
        c.setFillColor(.init(red: 0.97, green: 0.96, blue: 0.93, alpha: 1)); c.fill(CGRect(origin: .zero, size: size))
        let line = CTLineCreateWithAttributedString(NSAttributedString(string: "From the Mac: " + typed, attributes: [.font: NSFont.systemFont(ofSize: 26), .foregroundColor: NSColor.black]))
        c.textPosition = CGPoint(x: 30, y: h - 60); CTLineDraw(line, c)
        c.setFillColor(.init(red: 0.9, green: 0.3, blue: 0.2, alpha: 1)); c.fillEllipse(in: CGRect(x: spot.x * size.width - 8, y: (1 - spot.y) * size.height - 8, width: 16, height: 16))
        CVPixelBufferUnlockBaseAddress(b, [])
        encoder.encode(b, at: CMClockGetTime(CMClockGetHostTimeClock()))
    }
    let say = { @Sendable in link.send(.window(title: "Stand-in", width: size.width, height: size.height)); draw() }
    link.onMessage = { m in
        switch m {
        case .listApps: link.send(.apps([RemoteApp(id: "stand.in", name: "Stand-in", icon: nil)]))
        case .screen(_, _, _, let old): encoder.codec = old == true ? .h264 : .hevc
        case .open: say()
        case .key(let code, let down, let flags, let text): if down { print("key", code, String(flags >> 17, radix: 2), text); typed += text.isEmpty || flags >> 18 != 0 ? "[\(code)]" : text; draw() }
        case .pointer(let p): if p.kind == .down { print("press", p.button, p.clicks, (p.x * 100).rounded(), (p.y * 100).rounded()); spot = CGPoint(x: p.x, y: p.y); draw() }
        case .scroll(_, _, let dx, let dy): print("scroll", dx, dy)
        case .resize(let w, let h): size = CGSize(width: w, height: h); say()
        case .copied(let t): print("copied", t)
        case .close: link.send(.closed)
        default: break
        }
    }
    link.onEnd = { print("ended", link.refusal ?? ""); exit(0) }
    link.start()
    try? await Task.sleep(for: .seconds(90))
}
