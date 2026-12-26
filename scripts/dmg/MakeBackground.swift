// Draws the disk image window's background: warm paper, an arrow from
// Trace Engine to Applications, and one line saying what to do.
//   swift scripts/dmg/MakeBackground.swift <out folder>
// Writes background.png (1x) and background@2x.png. The window is 600x380,
// with the icons centred at (160, 180) and (440, 180), Finder coordinates.
import AppKit
import CoreText

let out = URL(fileURLWithPath: CommandLine.arguments.dropFirst().first ?? ".")
let size = CGSize(width: 600, height: 380)

// The Trace typeface, from the app's own fonts, when it loads.
let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
let archivo = root.appendingPathComponent("app/Sources/TraceEngineUI/Fonts/archivo-var-latin.woff2")
CTFontManagerRegisterFontsForURL(archivo as CFURL, .process, nil)

func draw(scale: CGFloat) -> Data {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(size.width * scale), pixelsHigh: Int(size.height * scale),
                               bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                               colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    rep.size = size
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    let cg = NSGraphicsContext.current!.cgContext

    // Paper, with a soft warm glow behind the icons.
    NSColor(srgbRed: 0.980, green: 0.969, blue: 0.945, alpha: 1).setFill()
    NSRect(origin: .zero, size: size).fill()
    let glow = NSGradient(colors: [NSColor(srgbRed: 0.99, green: 0.93, blue: 0.88, alpha: 0.9),
                                   NSColor(srgbRed: 0.980, green: 0.969, blue: 0.945, alpha: 0)])!
    glow.draw(fromCenter: NSPoint(x: 300, y: 200), radius: 0, toCenter: NSPoint(x: 300, y: 200), radius: 300, options: [])

    // The arrow, between the icons (y flipped: Finder's 180 from the top).
    let navy = NSColor(srgbRed: 0x0B / 255, green: 0x1F / 255, blue: 0x3A / 255, alpha: 0.55)
    let y = size.height - 180
    let path = NSBezierPath()
    path.move(to: NSPoint(x: 240, y: y))
    path.curve(to: NSPoint(x: 356, y: y), controlPoint1: NSPoint(x: 275, y: y + 22), controlPoint2: NSPoint(x: 321, y: y + 22))
    path.lineWidth = 2.5
    path.lineCapStyle = .round
    navy.setStroke()
    path.stroke()
    let head = NSBezierPath()
    head.move(to: NSPoint(x: 345, y: y + 12))
    head.line(to: NSPoint(x: 358, y: y - 1))
    head.line(to: NSPoint(x: 342, y: y - 6))
    head.lineWidth = 2.5
    head.lineCapStyle = .round
    head.lineJoinStyle = .round
    head.stroke()

    // What to do.
    let font = NSFont(name: "Archivo", size: 15) ?? NSFont.systemFont(ofSize: 15, weight: .medium)
    let para = NSMutableParagraphStyle()
    para.alignment = .center
    let text = NSAttributedString(string: "Drag Trace Engine into Applications", attributes: [
        .font: font, .paragraphStyle: para,
        .foregroundColor: NSColor(srgbRed: 0x1D / 255, green: 0x23 / 255, blue: 0x30 / 255, alpha: 0.8)])
    text.draw(in: NSRect(x: 0, y: 56, width: size.width, height: 24))
    _ = cg
    NSGraphicsContext.restoreGraphicsState()
    return rep.representation(using: .png, properties: [:])!
}

try FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)
try draw(scale: 1).write(to: out.appendingPathComponent("background.png"))
try draw(scale: 2).write(to: out.appendingPathComponent("background@2x.png"))
print("wrote background.png and background@2x.png")
