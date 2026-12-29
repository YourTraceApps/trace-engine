import AVFoundation

/// Plays the sound of an app on another computer as it comes. It holds a few
/// hundredths of a second, so an uneven network isn't heard, and never more
/// than a quarter of one, so the sound stays with the picture.
public final class Speaker: @unchecked Sendable {
    private let lock = NSLock()
    private var ring = [Float](repeating: 0, count: 2 * 48_000)
    private var read = 0, held = 0 // samples, both sides counted
    private var filling = true
    private let ready = 2 * 48 * 40, most = 2 * 48 * 250

    private let work = DispatchQueue(label: "trace.window.sound", qos: .userInteractive)
    private var engine: AVAudioEngine?
    private var last = ContinuousClock.now
    private var over = false

    public init() {}

    public func play(_ d: Data) {
        let n = d.count / 4 * 2
        guard n > 0, n <= ring.count / 2 else { return }
        lock.withLock {
            var at = (read + held) % ring.count
            d.withUnsafeBytes { b in
                for i in 0..<n {
                    ring[at] = Float(Int16(littleEndian: b.loadUnaligned(fromByteOffset: i * 2, as: Int16.self))) / 32768
                    at += 1; if at == ring.count { at = 0 }
                }
            }
            held += n
            if held > most { let drop = held - ready; read = (read + drop) % ring.count; held -= drop }
        }
        work.async { [self] in last = .now; if engine == nil, !over { start() } }
    }

    public func stop() { work.async { [self] in over = true; engine?.stop(); engine = nil } }

    /// Fills a stretch of sound for the Mac to play.
    func fill(_ n: Int, _ put: (Int, Float, Float) -> Void) {
        lock.withLock {
            if filling, held >= ready { filling = false }
            for i in 0..<n {
                guard !filling, held >= 2 else { filling = true; put(i, 0, 0); continue }
                put(i, ring[read], ring[read + 1])
                read = (read + 2) % ring.count; held -= 2
            }
        }
    }

    private func start() {
        let e = AVAudioEngine()
        guard let form = AVAudioFormat(standardFormatWithSampleRate: 48_000, channels: 2) else { return }
        let node = AVAudioSourceNode(format: form) { [weak self] _, _, n, list in
            let b = UnsafeMutableAudioBufferListPointer(list)
            guard b.count == 2, let l = b[0].mData?.assumingMemoryBound(to: Float.self), let r = b[1].mData?.assumingMemoryBound(to: Float.self) else { return noErr }
            guard let self else { for i in 0..<Int(n) { l[i] = 0; r[i] = 0 }; return noErr }
            self.fill(Int(n)) { l[$0] = $1; r[$0] = $2 }
            return noErr
        }
        e.attach(node); e.connect(node, to: e.mainMixerNode, format: form)
        do { try e.start() } catch { return }
        engine = e
        rest()
    }

    /// Lets go of the Mac's speakers once nothing has played for a while, or
    /// they have changed: the next sound starts afresh on the new ones.
    private func rest() {
        work.asyncAfter(deadline: .now() + 1) { [weak self] in
            guard let self, let e = engine else { return }
            if e.isRunning, last.duration(to: .now) < .seconds(5) { return rest() }
            e.stop(); engine = nil
        }
    }
}
