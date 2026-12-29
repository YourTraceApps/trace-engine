import AVFoundation

/// Sends what this Mac's microphone hears to an app on another computer. It
/// is on only while that app is recording.
final class Microphone: @unchecked Sendable {
    private let work = DispatchQueue(label: "trace.window.microphone", qos: .userInteractive)
    private let send: @Sendable (Data) -> Void
    /// How loud it is now, from 0 to 1.
    private let level: @Sendable (Float) -> Void
    private var engine: AVAudioEngine?
    private var watcher: (any NSObjectProtocol)?
    private var wanted = false

    init(send: @escaping @Sendable (Data) -> Void, level: @escaping @Sendable (Float) -> Void) { self.send = send; self.level = level }

    /// Whether macOS lets this app hear the microphone. It asks the person
    /// the first time.
    static func allowed() async -> Bool { await AVCaptureDevice.requestAccess(for: .audio) }

    func start() { work.async { [self] in wanted = true; if engine == nil { begin() } } }
    func stop() { work.async { [self] in wanted = false; end() } }

    private func begin() {
        let e = AVAudioEngine(), from = e.inputNode.outputFormat(forBus: 0)
        guard from.sampleRate > 0, from.channelCount > 0,
              let to = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 48_000, channels: 2, interleaved: true),
              let turn = AVAudioConverter(from: from, to: to) else { return }
        if from.channelCount == 1 { turn.channelMap = [0, 0] }
        let send = send, level = level
        e.inputNode.installTap(onBus: 0, bufferSize: 1024, format: from) { b, _ in
            let room = AVAudioFrameCount((Double(b.frameLength) * 48_000 / from.sampleRate).rounded(.up)) + 64
            guard let out = AVAudioPCMBuffer(pcmFormat: to, frameCapacity: room) else { return }
            nonisolated(unsafe) var given = false
            nonisolated(unsafe) let b = b
            var why: NSError?
            turn.convert(to: out, error: &why) { _, state in
                if given { state.pointee = .noDataNow; return nil }
                given = true; state.pointee = .haveData; return b
            }
            guard why == nil, out.frameLength > 0, let d = out.int16ChannelData else { return }
            var sum: Float = 0
            for i in stride(from: 0, to: Int(out.frameLength) * 2, by: 2) { let v = Float(d[0][i]) / 32768; sum += v * v }
            level(min(1, (sum / Float(out.frameLength)).squareRoot() * 9))
            // In small parts, so none is too long for the other side to hold.
            let all = Data(bytes: d[0], count: Int(out.frameLength) * 4)
            for at in stride(from: 0, to: all.count, by: 1920) { send(Data(all[at..<min(at + 1920, all.count)])) }
        }
        do { try e.start() } catch { e.inputNode.removeTap(onBus: 0); return }
        engine = e
        // Headphones came or went: start again on what is there now.
        watcher = NotificationCenter.default.addObserver(forName: .AVAudioEngineConfigurationChange, object: e, queue: nil) { [weak self] _ in
            self?.work.async { guard let self, self.wanted else { return }; self.end(); self.begin() }
        }
    }

    private func end() {
        if let watcher { NotificationCenter.default.removeObserver(watcher) }
        watcher = nil
        engine?.inputNode.removeTap(onBus: 0); engine?.stop(); engine = nil
    }
}
