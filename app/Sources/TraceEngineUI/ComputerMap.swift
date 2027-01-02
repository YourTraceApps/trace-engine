import SwiftUI
import TraceEngineCore

/// The picture of someone's computers: what they add up to, and each one
/// joined to this Mac, lit up while it works.
public struct ComputerMap: View {
    let together: Together
    let remove: ((Together.Machine) -> Void)?
    @Environment(\.accessibilityReduceMotion) private var still

    private let wake: ((Together.Machine) -> Void)?

    public init(together: Together, remove: ((Together.Machine) -> Void)? = nil, wake: ((Together.Machine) -> Void)? = nil) {
        self.together = together; self.remove = remove; self.wake = wake
    }

    private static let tile = CGSize(width: 164, height: 120)
    private static let gap: CGFloat = 12, drop: CGFloat = 40
    private var others: [Together.Machine] { together.machines.filter { !$0.isThis } }
    private var rows: Int { max(1, (others.count + 2) / 3) }
    private var height: CGFloat { Self.tile.height + CGFloat(rows) * (Self.tile.height + Self.drop) }

    public var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 10) {
                Text(together.title).font(.system(size: 17, weight: .semibold))
                HStack(alignment: .top, spacing: 0) {
                    stat("\(together.cores)", "processor cores")
                    if together.gpuCores > 0 { stat("\(together.gpuCores)", "graphics cores") }
                    stat("\(Int(together.memoryGB.rounded())) GB", "memory")
                    if together.graphicsGB > 0 { stat("\(together.graphicsGB) GB", "on graphics cards") }
                    if together.freeDiskGB >= 1 { stat(Together.space(together.freeDiskGB), "storage free") }
                }
            }
            if let split = together.split { splitBar(split) }
            GeometryReader { g in
                ZStack(alignment: .topLeading) {
                    lines(width: g.size.width)
                    if let me = together.machines.first(where: \.isThis) { place(MachineTile(machine: me, remove: nil), at: home(g.size.width)) }
                    ForEach(Array(others.enumerated()), id: \.element.id) { i, m in
                        place(MachineTile(machine: m, remove: remove, wake: wake), at: spot(i, g.size.width))
                    }
                    if others.isEmpty { place(EmptyTile(), at: spot(0, g.size.width)) }
                }
            }
            .frame(height: height)
        }
        .padding(.vertical, 6)
    }

    /// The model the computers run together, as one bar cut into the part
    /// each holds, in the colour its tile has.
    private func splitBar(_ split: PoolState.Split) -> some View {
        let total = split.parts.reduce(0) { $0 + $1.gb }
        return VStack(alignment: .leading, spacing: 7) {
            HStack(alignment: .firstTextBaseline) {
                Text(split.model).font(.system(size: 13, weight: .semibold)).lineLimit(1)
                Spacer()
                Text(together.splitText).font(.caption).foregroundStyle(.secondary)
            }
            GeometryReader { g in
                let room = g.size.width - 2 * CGFloat(split.parts.count - 1)
                HStack(spacing: 2) {
                    ForEach(Array(split.parts.enumerated()), id: \.offset) { i, p in
                        Rectangle().fill(JobPlaces.colours[i % JobPlaces.colours.count])
                            .opacity(split.ready ? 1 : 0.45)
                            .frame(width: room * CGFloat(total > 0 ? p.gb / total : 1 / Double(split.parts.count)))
                    }
                }
            }
            .frame(height: 12).clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
        }
        .accessibilityElement(children: .combine)
    }

    private func stat(_ value: String, _ label: String) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(value).font(.system(size: 22, weight: .semibold, design: .rounded)).monospacedDigit().lineLimit(1).minimumScaleFactor(0.8)
            Text(label).font(.caption).foregroundStyle(.secondary)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
    }

    private func place(_ view: some View, at p: CGPoint) -> some View {
        view.frame(width: Self.tile.width, height: Self.tile.height).offset(x: p.x, y: p.y)
    }

    private func home(_ width: CGFloat) -> CGPoint { CGPoint(x: (width - Self.tile.width) / 2, y: 0) }

    /// The top left of the i-th other computer, three to a row, each row centred.
    private func spot(_ i: Int, _ width: CGFloat) -> CGPoint {
        let row = i / 3, inRow = min(3, max(1, others.count) - row * 3)
        let total = CGFloat(inRow) * Self.tile.width + CGFloat(inRow - 1) * Self.gap
        return CGPoint(x: (width - total) / 2 + CGFloat(i % 3) * (Self.tile.width + Self.gap),
                       y: CGFloat(row + 1) * (Self.tile.height + Self.drop))
    }

    /// Down from this Mac, along above the row, and down to the computer.
    private func path(to i: Int, _ width: CGFloat) -> Path {
        let end = spot(i, width), x = end.x + Self.tile.width / 2, mid = width / 2, y = end.y - Self.drop / 2
        let r = min(10, abs(x - mid) / 2), side: CGFloat = x < mid ? -1 : 1
        var p = Path()
        p.move(to: CGPoint(x: mid, y: Self.tile.height))
        p.addLine(to: CGPoint(x: mid, y: y - r))
        p.addQuadCurve(to: CGPoint(x: mid + side * r, y: y), control: CGPoint(x: mid, y: y))
        p.addLine(to: CGPoint(x: x - side * r, y: y))
        p.addQuadCurve(to: CGPoint(x: x, y: y + r), control: CGPoint(x: x, y: y))
        p.addLine(to: CGPoint(x: x, y: end.y))
        return p
    }

    @ViewBuilder private func lines(width: CGFloat) -> some View {
        let busy = others.contains(where: \.working)
        TimelineView(.animation(minimumInterval: 1 / 30, paused: still || !busy)) { t in
            Canvas { ctx, _ in
                if others.isEmpty {
                    ctx.stroke(path(to: 0, width), with: .color(Theme.rule), style: StrokeStyle(lineWidth: 1.5, dash: [4, 4]))
                }
                for (i, m) in others.enumerated() where !m.working {
                    ctx.stroke(path(to: i, width), with: .color(m.here ? Color.secondary.opacity(0.45) : Theme.rule),
                               style: StrokeStyle(lineWidth: 1.5, dash: m.here ? [] : [4, 4]))
                }
                let shift = t.date.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: 1) * 24
                for (i, m) in others.enumerated() where m.working {
                    let p = path(to: i, width)
                    ctx.stroke(p, with: .color(Color.accentColor.opacity(0.25)), style: StrokeStyle(lineWidth: 2.5))
                    ctx.stroke(p, with: .color(Color.accentColor), style: StrokeStyle(lineWidth: 2.5, lineCap: .round, dash: [4, 8], dashPhase: -shift))
                }
            }
        }
        .accessibilityHidden(true)
    }
}

/// One computer in the picture.
private struct MachineTile: View {
    let machine: Together.Machine
    let remove: ((Together.Machine) -> Void)?
    var wake: ((Together.Machine) -> Void)?

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 7) {
                Image(systemName: computerSymbol(machine.kind)).font(.system(size: 14))
                    .foregroundStyle(machine.working || machine.part != nil ? tint : .secondary)
                Text(machine.name).font(.system(size: 12.5, weight: .semibold)).foregroundStyle(Color.primary).lineLimit(1)
                Spacer(minLength: 0)
                if let remove {
                    Menu {
                        Button("Remove \(machine.name)", role: .destructive) { remove(machine) }
                    } label: { Image(systemName: "ellipsis") }
                        .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
                        .accessibilityLabel("Options for \(machine.name)")
                }
            }
            Text(line(machine.cores > 0 ? "\(machine.cores) cores" : "", machine.memoryGB >= 1 ? "\(Int(machine.memoryGB.rounded())) GB" : ""))
            Text(graphics).lineLimit(1).truncationMode(.tail).help(machine.graphics)
            if machine.freeDiskGB >= 1 { Text("\(Together.space(machine.freeDiskGB)) free") }
            Spacer(minLength: 0)
            HStack(spacing: 5) {
                Circle().fill(machine.working || machine.part != nil ? tint : machine.here && machine.state.hasPrefix("Ready") ? Theme.good : Theme.faint).frame(width: 6, height: 6)
                Text(machine.doing).lineLimit(1).foregroundStyle(machine.part != nil ? AnyShapeStyle(.primary) : machine.working ? AnyShapeStyle(Color.accentColor) : AnyShapeStyle(.secondary))
                if machine.canWake, let wake {
                    Spacer(minLength: 0)
                    Button(machine.didntWake ? "Try Again" : "Wake") { wake(machine) }.controlSize(.small)
                }
            }
        }
        .font(.system(size: 11))
        .foregroundStyle(.secondary)
        .padding(10)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(Theme.bg, in: shape)
        .overlay(shape.strokeBorder(machine.working || machine.part != nil ? tint : Theme.rule, lineWidth: machine.working || machine.part != nil ? 1.5 : 1))
        .opacity(machine.here ? 1 : 0.6)
        .accessibilityElement(children: .contain)
    }

    /// The colour of its part of the model they run together.
    private var tint: Color { machine.part.map { JobPlaces.colours[$0 % JobPlaces.colours.count] } ?? .accentColor }

    private var shape: RoundedRectangle { RoundedRectangle(cornerRadius: 11, style: .continuous) }

    private var graphics: String {
        // The maker's name is left out so the part that differs fits.
        let name = ["Apple ", "NVIDIA ", "GeForce ", "AMD ", "Radeon ", "Intel "].reduce(machine.graphics) { $0.replacingOccurrences(of: $1, with: "") }
        if machine.gpuCores > 0 { return "\(name) · \(machine.gpuCores)-core GPU" }
        return machine.graphicsGB > 0 ? "\(name) · \(machine.graphicsGB) GB" : name
    }

    private func line(_ parts: String...) -> String { parts.filter { !$0.isEmpty }.joined(separator: " · ") }
}

/// A picture that fits the name, where it says.
public func computerSymbol(_ name: String) -> String {
    let n = name.lowercased()
    if n.contains("mini") { return "macmini" }
    if n.contains("studio") { return "macstudio" }
    if n.contains("imac") { return "desktopcomputer" }
    if n.contains("book") || n.contains("laptop") { return "laptopcomputer" }
    if n.contains("server") { return "xserve" }
    return "pc"
}

/// Where the first other computer will be.
private struct EmptyTile: View {
    var body: some View {
        VStack(spacing: 5) {
            Image(systemName: "plus").font(.system(size: 15, weight: .medium))
            Text("Connect another\nand it adds up here").multilineTextAlignment(.center).font(.system(size: 11))
        }
        .foregroundStyle(.secondary)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous)
            .strokeBorder(Theme.rule, style: StrokeStyle(lineWidth: 1.5, dash: [4, 4])))
    }
}

/// Which computers did a job, as one bar in their colours with a key.
public struct JobPlaces: View {
    let places: [Job.Place]
    let total: Int
    public init(job: Job) { places = job.places; total = job.pieces }
    public init(activity: AppActivity) { places = activity.places; total = activity.answers }
    static let colours: [Color] = [.accentColor, .orange, .teal, .purple, .pink, .green]

    public var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            GeometryReader { g in
                HStack(spacing: 1.5) {
                    ForEach(Array(places.enumerated()), id: \.offset) { i, p in
                        Rectangle().fill(Self.colours[i % Self.colours.count])
                            .frame(width: max(0, g.size.width * CGFloat(p.done) / CGFloat(max(1, total)) - 1.5))
                    }
                    Spacer(minLength: 0)
                }
            }
            .frame(height: 7).background(Color.primary.opacity(0.08)).clipShape(Capsule())
            .animation(.easeOut(duration: 0.3), value: places)
            HStack(spacing: 12) {
                ForEach(Array(places.enumerated()), id: \.offset) { i, p in
                    HStack(spacing: 5) {
                        Circle().fill(Self.colours[i % Self.colours.count]).frame(width: 7, height: 7)
                        Text("\(p.id.isEmpty ? "This Mac" : p.name) \(p.done)").monospacedDigit().lineLimit(1)
                    }
                }
            }
            .font(.caption).foregroundStyle(.secondary)
        }
        .accessibilityElement(children: .combine)
    }
}
