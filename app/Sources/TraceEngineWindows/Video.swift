import CoreMedia
import Foundation
import VideoToolbox

public func now() -> Double { CMClockGetTime(CMClockGetHostTimeClock()).seconds }

/// Compresses pictures with the Mac's own video hardware, set for the least
/// delay: no picture waits for a later one.
public final class Encoder: @unchecked Sendable {
    private var session: VTCompressionSession?
    private var size = (Int32(0), Int32(0))
    private var forceNext = true
    /// Set before the first picture.
    public var codec = Picture.Codec.hevc
    private let lock = NSLock()
    private let out: @Sendable (Picture) -> Void
    public init(_ out: @escaping @Sendable (Picture) -> Void) { self.out = out }
    deinit { if let session { VTCompressionSessionInvalidate(session) } }

    /// Makes the next picture one that stands on its own.
    public func refresh() { lock.withLock { forceNext = true } }

    public func encode(_ image: CVImageBuffer, at time: CMTime) {
        let w = Int32(CVPixelBufferGetWidth(image)), h = Int32(CVPixelBufferGetHeight(image))
        if session == nil || size != (w, h) { open(w, h) }
        guard let session else { return }
        let force = lock.withLock { defer { forceNext = false }; return forceNext }
        let props = force ? [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary : nil
        VTCompressionSessionEncodeFrame(session, imageBuffer: image, presentationTimeStamp: time, duration: .invalid, frameProperties: props, infoFlagsOut: nil) { [out, codec] status, _, sample in
            guard status == noErr, let sample, let p = Picture(sample, codec: codec, width: w, height: h) else { return }
            out(p)
        }
    }

    private func open(_ w: Int32, _ h: Int32) {
        if let session { VTCompressionSessionInvalidate(session) }
        session = nil; size = (w, h); refresh()
        let spec = [kVTVideoEncoderSpecification_EnableLowLatencyRateControl: true] as CFDictionary
        var s: VTCompressionSession?
        for encoder in [spec, nil] where s == nil {
            VTCompressionSessionCreate(allocator: nil, width: w, height: h, codecType: codec == .h264 ? kCMVideoCodecType_H264 : kCMVideoCodecType_HEVC, encoderSpecification: encoder, imageBufferAttributes: nil, compressedDataAllocator: nil, outputCallback: nil, refcon: nil, compressionSessionOut: &s)
        }
        guard let s else { return }
        let set = { (k: CFString, v: CFTypeRef) in _ = VTSessionSetProperty(s, key: k, value: v) }
        set(kVTCompressionPropertyKey_RealTime, kCFBooleanTrue)
        set(kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse)
        set(kVTCompressionPropertyKey_PrioritizeEncodingSpeedOverQuality, kCFBooleanTrue)
        set(kVTCompressionPropertyKey_ExpectedFrameRate, 60 as CFNumber)
        set(kVTCompressionPropertyKey_MaxKeyFrameInterval, 600 as CFNumber)
        // Text has to stay sharp: about 0.15 bits for each point at 60 a second.
        set(kVTCompressionPropertyKey_AverageBitRate, min(60_000_000, max(8_000_000, Int(w) * Int(h) * 9)) as CFNumber)
        VTCompressionSessionPrepareToEncodeFrames(s)
        session = s
    }
}

extension Picture {
    init?(_ sample: CMSampleBuffer, codec: Codec, width: Int32, height: Int32) {
        guard let block = CMSampleBufferGetDataBuffer(sample), let format = CMSampleBufferGetFormatDescription(sample) else { return nil }
        let n = CMBlockBufferGetDataLength(block)
        var data = Data(count: n)
        guard data.withUnsafeMutableBytes({ CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: n, destination: $0.baseAddress!) }) == noErr else { return nil }
        let info = (CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]])?.first
        var setup: [Data] = []
        let parameters = codec == .h264 ? CMVideoFormatDescriptionGetH264ParameterSetAtIndex : CMVideoFormatDescriptionGetHEVCParameterSetAtIndex
        if info?[kCMSampleAttachmentKey_NotSync] as? Bool != true {
            var count = 0
            _ = parameters(format, 0, nil, nil, &count, nil)
            for i in 0..<count {
                var p: UnsafePointer<UInt8>?, size = 0
                guard parameters(format, i, &p, &size, nil, nil) == noErr, let p else { return nil }
                setup.append(Data(bytes: p, count: size))
            }
        }
        self.init(time: CMSampleBufferGetPresentationTimeStamp(sample).seconds, width: width, height: height, setup: setup, data: data)
        self.codec = codec
    }
}

/// Turns received pictures back into something the screen can show.
public final class Unpacker {
    private var format: CMVideoFormatDescription?
    public init() {}

    /// nil until the first picture that stands on its own.
    public func sample(_ p: Picture) -> CMSampleBuffer? {
        if !p.setup.isEmpty {
            var f: CMVideoFormatDescription?
            let sets = p.setup.map { $0 as NSData }
            let pointers = sets.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }, sizes = sets.map(\.length)
            withExtendedLifetime(sets) {
                _ = p.codec == .h264
                    ? CMVideoFormatDescriptionCreateFromH264ParameterSets(allocator: nil, parameterSetCount: sets.count, parameterSetPointers: pointers, parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &f)
                    : CMVideoFormatDescriptionCreateFromHEVCParameterSets(allocator: nil, parameterSetCount: sets.count, parameterSetPointers: pointers, parameterSetSizes: sizes, nalUnitHeaderLength: 4, extensions: nil, formatDescriptionOut: &f)
            }
            format = f
        }
        guard let format else { return nil }
        var block: CMBlockBuffer?
        let n = p.data.count
        guard CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: n, blockAllocator: nil, customBlockSource: nil, offsetToData: 0, dataLength: n, flags: kCMBlockBufferAssureMemoryNowFlag, blockBufferOut: &block) == noErr, let block,
              p.data.withUnsafeBytes({ CMBlockBufferReplaceDataBytes(with: $0.baseAddress!, blockBuffer: block, offsetIntoDestination: 0, dataLength: n) }) == noErr else { return nil }
        var timing = CMSampleTimingInfo(duration: .invalid, presentationTimeStamp: CMTime(seconds: p.time, preferredTimescale: 1_000_000), decodeTimeStamp: .invalid)
        var size = n, sample: CMSampleBuffer?
        guard CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: format, sampleCount: 1, sampleTimingEntryCount: 1, sampleTimingArray: &timing, sampleSizeEntryCount: 1, sampleSizeArray: &size, sampleBufferOut: &sample) == noErr, let sample else { return nil }
        if let a = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true) as? [NSMutableDictionary] {
            a.first?[kCMSampleAttachmentKey_DisplayImmediately] = true
        }
        return sample
    }
}
