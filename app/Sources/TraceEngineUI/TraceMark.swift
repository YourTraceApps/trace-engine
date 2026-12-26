import SwiftUI

// Kept in step with kit/swift/TraceConnect.swift, which carries the same shape.

/// The Trace loop, the brand mark, as a shape. Stroke it with round caps.
public struct TraceMark: Shape {
    public init() {}

    public func path(in rect: CGRect) -> Path {
        // Drawn on the official artwork's 1024 grid, then fitted to rect.
        let box = CGRect(x: 150, y: 245, width: 725, height: 525)
        let s = min(rect.width / box.width, rect.height / box.height)
        let ox = rect.midX - box.midX * s, oy = rect.midY - box.midY * s
        func p(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: ox + x * s, y: oy + y * s) }
        var path = Path()
        path.move(to: p(326, 768))
        path.addCurve(to: p(158, 560), control1: p(220, 750), control2: p(150, 670))
        path.addCurve(to: p(612, 253), control1: p(170, 410), control2: p(400, 262))
        path.addCurve(to: p(866, 460), control1: p(790, 246), control2: p(872, 340))
        path.addCurve(to: p(596, 694), control1: p(858, 600), control2: p(740, 700))
        path.addCurve(to: p(411, 615), control1: p(520, 691), control2: p(455, 662))
        return path
    }
}
