import AppKit
import SwiftUI

// Trace Engine's app icon, built like the rest of the family (family B,
// "cut disc, soft", trace-promo/icon-lab/export.html): a cream disc with the
// Trace loop cut out boldly, on a Trace navy gradient running from the top
// left towards the bottom, with the disc's soft drop shadow. For macOS the
// square is inset to the standard 824 px body with rounded corners; inside
// it the proportions match the family's 1024 px design.
struct Icon: View {
    /// Full bleed: an opaque square with no inset, like the iOS icons and the
    /// website's icon files. Otherwise the macOS rounded square.
    var fullBleed = false
    let cream = Color(red: 1, green: 0xF8 / 255, blue: 0xEA / 255)
    var scale: Double { fullBleed ? 1 : 824.0 / 1024.0 }
    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: fullBleed ? 0 : 185, style: .continuous)
                .fill(LinearGradient(colors: [Color(red: 0x2A / 255, green: 0x44 / 255, blue: 0x68 / 255),
                                              Color(red: 0x0B / 255, green: 0x1F / 255, blue: 0x3A / 255)],
                                     startPoint: UnitPoint(x: 0, y: 0), endPoint: UnitPoint(x: 0.4, y: 1)))
                .frame(width: fullBleed ? 1024 : 824, height: fullBleed ? 1024 : 824)
            ZStack {
                Circle().fill(cream).frame(width: 600 * scale, height: 600 * scale)
                TraceMark()
                    .stroke(style: StrokeStyle(lineWidth: 64 * scale, lineCap: .round))
                    .frame(width: 400 * scale, height: 400 * scale)
                    .blendMode(.destinationOut)
            }
            .compositingGroup()
            .shadow(color: .black.opacity(0.22), radius: 22 * scale, y: 18 * scale)
        }
        .frame(width: 1024, height: 1024)
    }
}

@main struct Make { @MainActor static func main() {
    let out = URL(fileURLWithPath: CommandLine.arguments[1])
    try? FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)
    for (px, name) in [(16, "16x16"), (32, "16x16@2x"), (32, "32x32"), (64, "32x32@2x"), (128, "128x128"),
                       (256, "128x128@2x"), (256, "256x256"), (512, "256x256@2x"), (512, "512x512"), (1024, "512x512@2x")] {
        let r = ImageRenderer(content: Icon())
        r.scale = Double(px) / 1024
        let png = NSBitmapImageRep(cgImage: r.cgImage!).representation(using: .png, properties: [:])!
        try! png.write(to: out.appendingPathComponent("icon_\(name).png"))
    }
    // The website's copy: full bleed, 1024 px, no transparency.
    let r = ImageRenderer(content: Icon(fullBleed: true))
    r.scale = 1
    let ctx = CGContext(data: nil, width: 1024, height: 1024, bitsPerComponent: 8, bytesPerRow: 0,
                        space: CGColorSpace(name: CGColorSpace.sRGB)!,
                        bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
    ctx.draw(r.cgImage!, in: CGRect(x: 0, y: 0, width: 1024, height: 1024))
    let flat = NSBitmapImageRep(cgImage: ctx.makeImage()!)
    try! flat.representation(using: .png, properties: [:])!.write(to: out.appendingPathComponent("site-1024.png"))
}}
