import AppKit
import QuartzCore
import InputShareCore

/// Liquid-glass edge handoff feedback.
/// - Approach: inside `zone` of the edge a small bead condenses at the cursor, already sitting in a
///   low glass lens on the edge; pushing drains it into the edge (nothing rises into the screen).
/// - Send: the bead is pulled through the edge and a ripple runs out along it.
/// - Receive: the lens swells, a bead breaks out with the cursor, pinches off and dissolves.
/// The shape is a signed distance field (height-field lens + ellipse bead, smooth-unioned) used as
/// the mask of a system glass view, with a Glisse-style rim light drawn on top.
final class EdgeTransition {
    /// Distance from the edge (pt) where the cursor is first recognised (~15% of a 53pt Dock).
    static let zone = 8.0
    fileprivate static let extent = 96.0

    private var panel: NSPanel?
    private let surface = EdgeSurface(frame: .zero)
    private var activeEdge: Edge = .bottom
    private var activeScreen: MacScreen?
    private var cachedPrimaryHeight = CGDisplayBounds(CGMainDisplayID()).height

    var isReceiving: Bool { surface.scene.phase == .emerge }

    /// Cursor inside the recognition zone without pushing.
    func hover(screen: MacScreen, edge: Edge, point: Point) {
        let s = surface.scene
        switch s.phase {
        case .idle, .cancel: break
        case .approach: if s.push > 0 { return }
        case .absorb, .emerge: return
        }
        prepare(screen: screen, edge: edge, point: point)
        s.approach(push: 0)
        surface.kick()
    }

    /// Cursor left the recognition zone.
    func endHover() {
        let s = surface.scene
        guard panel?.isVisible == true, s.phase == .approach, s.push == 0 else { return }
        s.cancel(); surface.kick()
    }

    func sending(screen: MacScreen, edge: Edge, point: Point, progress: Double, direction: Point = Point(0, 0)) {
        guard surface.scene.phase != .absorb else { return }
        prepare(screen: screen, edge: edge, point: point)
        surface.scene.approach(push: max(0.02, progress))
        surface.kick()
    }

    func sent() {
        guard panel?.isVisible == true else { return }
        surface.scene.absorb(); surface.kick()
    }

    func cancelSending() {
        guard panel?.isVisible == true, surface.scene.phase == .approach else { return }
        surface.scene.cancel(); surface.kick()
    }

    func returned(screen: MacScreen, edge: Edge, point: Point, direction: Point = Point(0, 0)) {
        prepare(screen: screen, edge: edge, point: point)
        surface.scene.emerge(); surface.kick()
    }

    func updateReceive(screen: MacScreen, point: Point, direction: Point) {
        guard isReceiving else { return }
        surface.scene.cursor = Self.local(point, (activeScreen ?? screen).bounds, activeEdge)
        surface.kick()
    }

    func dismiss() {
        guard panel?.isVisible == true else { return }
        surface.scene.cancel(); surface.kick()
    }

    // Compatibility shims for preview/legacy call sites.
    func contact(screen: MacScreen, edge: Edge, point: Point, progress: Double, direction: Point = Point(0, 0)) {
        sending(screen: screen, edge: edge, point: point, progress: progress, direction: direction)
    }
    func entering() {}
    func entered() { sent() }

    /// (along the edge, distance in from the edge) in points.
    private static func local(_ p: Point, _ r: Rect, _ edge: Edge) -> CGPoint {
        switch edge {
        case .bottom: return CGPoint(x: p.x - r.x, y: max(0, r.maxY - 1 - p.y))
        case .top: return CGPoint(x: p.x - r.x, y: max(0, p.y - r.y))
        case .left: return CGPoint(x: p.y - r.y, y: max(0, p.x - r.x))
        case .right: return CGPoint(x: p.y - r.y, y: max(0, r.maxX - 1 - p.x))
        }
    }

    private func prepare(screen: MacScreen, edge: Edge, point: Point) {
        if activeScreen?.id != screen.id || panel?.isVisible != true {
            cachedPrimaryHeight = CGDisplayBounds(CGMainDisplayID()).height
        }
        activeScreen = screen
        let r = screen.bounds, primaryHeight = cachedPrimaryHeight
        let y = primaryHeight - r.maxY
        let extent = Self.extent
        let frame: NSRect
        switch edge {
        case .right: frame = NSRect(x: r.maxX - extent, y: y, width: extent, height: r.height)
        case .left: frame = NSRect(x: r.x, y: y, width: extent, height: r.height)
        case .top: frame = NSRect(x: r.x, y: primaryHeight - r.y - extent, width: r.width, height: extent)
        case .bottom: frame = NSRect(x: r.x, y: y, width: r.width, height: extent)
        }
        if panel == nil {
            let p = NSPanel(contentRect: frame, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
            p.isOpaque = false; p.backgroundColor = .clear; p.hasShadow = false
            p.level = NSWindow.Level(rawValue: NSWindow.Level.statusBar.rawValue + 1)
            p.ignoresMouseEvents = true; p.hidesOnDeactivate = false
            p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
            p.animationBehavior = .none
            p.contentView = surface; p.isReleasedWhenClosed = false; panel = p
            surface.onFinished = { [weak p] in p?.orderOut(nil) }
        }
        let edgeChanged = edge != activeEdge || panel!.frame != frame
        activeEdge = edge
        if edgeChanged {
            panel!.setFrame(frame, display: false)
            surface.frame = NSRect(origin: .zero, size: frame.size)
        }
        surface.edge = edge
        if edgeChanged || !panel!.isVisible { surface.scene.reset() }
        surface.scene.cursor = Self.local(point, r, edge)
        if !panel!.isVisible { panel!.orderFrontRegardless() }
    }
}

// MARK: - Motion

private struct Spring {
    var x: Double, v = 0.0, target: Double
    var k: Double, c: Double
    init(_ x: Double, k: Double, zeta: Double) {
        self.x = x; target = x; self.k = k; c = 2 * zeta * sqrt(k)
    }
    mutating func tune(k: Double, zeta: Double) { self.k = k; c = 2 * zeta * sqrt(k) }
    mutating func step(_ dt: Double) {
        var t = dt
        while t > 0 {
            let h = min(t, 1.0 / 480)
            v += (-k * (x - target) - c * v) * h
            x += v * h
            t -= h
        }
    }
    mutating func snap(_ value: Double) { x = value; v = 0; target = value }
    var settled: Bool { abs(x - target) < 0.02 && abs(v) < 0.05 }
}

/// All lengths in points; `cursor.x` runs along the edge, `cursor.y` is the distance in from it.
private final class LiquidScene {
    enum Phase { case idle, approach, absorb, emerge, cancel }
    private(set) var phase: Phase = .idle
    private var phaseTime = 0.0
    private(set) var push = 0.0
    var cursor = CGPoint.zero
    /// Receive: the bead has pinched off the surface.
    private(set) var detached = false
    private var detachTime = 0.0
    /// Smooth-union radius; shrinks as the liquid is stretched so the neck thins before it pinches.
    private var blend = 18.0
    /// Distance in from the edge (pt) where the stretched liquid pinches off.
    static let pinch = 46.0

    // Pool: glass lens lying on the edge.
    var poolX = Spring(0, k: 260, zeta: 0.85)
    var poolW = Spring(0, k: 300, zeta: 0.7)
    var poolH = Spring(0, k: 380, zeta: 0.62)
    // Drop: glass bead carrying the cursor.
    var dropX = Spring(0, k: 520, zeta: 0.8)
    var dropY = Spring(0, k: 520, zeta: 0.72)
    var dropW = Spring(0, k: 240, zeta: 0.78)
    var dropH = Spring(0, k: 380, zeta: 0.6)
    // Ripple beads sliding outward along the edge after an absorb.
    var rippleOff = Spring(0, k: 90, zeta: 1.0)
    var rippleS = Spring(0, k: 160, zeta: 0.9)

    private var all: [WritableKeyPath<LiquidScene, Spring>] {
        [\.poolX, \.poolW, \.poolH, \.dropX, \.dropY, \.dropW, \.dropH, \.rippleOff, \.rippleS]
    }

    func reset() {
        phase = .idle; phaseTime = 0; push = 0; detached = false; blend = 18
        var me = self
        for s in all { me[keyPath: s].snap(0) }
    }

    private var empty: Bool {
        (poolW.x < 1 || poolH.x < 0.15) && (dropW.x < 0.8 || dropH.x < 0.8) && rippleS.x < 0.3
    }

    func approach(push newPush: Double) {
        if phase == .idle || (phase != .approach && empty) {
            dropX.snap(cursor.x); dropY.snap(cursor.y); poolX.snap(cursor.x)
            dropW.snap(0); dropH.snap(0); poolW.snap(0); poolH.snap(0); rippleS.snap(0)
        }
        if phase != .approach { phase = .approach; phaseTime = 0; detached = false; dropY.tune(k: 520, zeta: 0.72); poolH.tune(k: 380, zeta: 0.62); restoreDropSize() }
        blend = 18
        push = max(0, min(1, newPush))
        let p = max(0, min(1, 1 - Double(cursor.y) / EdgeTransition.zone))
        let near = p * p * (3 - 2 * p)
        let q = push
        let total = 0.45 * near + 0.55 * q
        let on = p > 0.001 || q > 0
        let d = on ? 15 + 4 * near - 6 * q : 0
        dropX.target = Double(cursor.x)
        dropW.target = d
        dropH.target = d * (1 + 0.35 * q)                       // a slight tear as it drains
        dropY.target = Double(cursor.y) - 0.22 * d - 0.9 * d * q
        poolX.target = Double(cursor.x)
        poolW.target = on ? 150 + 150 * total : 0
        poolH.target = on ? 6 + 5 * total : 0
        rippleS.target = 0
    }

    func absorb() {
        if dropW.x < 4 || dropH.x < 4 {
            dropX.snap(cursor.x); dropY.snap(max(0, cursor.y) - 3); dropW.snap(14); dropH.snap(14)
            if poolW.x < 40 { poolX.snap(cursor.x); poolW.snap(150); poolH.snap(7) }
        }
        phase = .absorb; phaseTime = 0; push = 0; detached = false; blend = 18
        dropY.tune(k: 900, zeta: 0.9); poolH.tune(k: 380, zeta: 0.62); restoreDropSize()
        dropY.target = -40; dropW.target = 6; dropH.target = 30
        poolW.target = 320; poolH.target = 12
        rippleOff.snap(10); rippleOff.target = 170
        rippleS.snap(14); rippleS.target = 0
    }

    func cancel() {
        guard phase != .idle else { return }
        phase = .cancel; phaseTime = 0; push = 0
        dropW.target = 0; dropH.target = 0; poolW.target = 0; poolH.target = 0; rippleS.target = 0
        dropY.target = Double(cursor.y)
    }

    func emerge() {
        let x = Double(cursor.x)
        let carry = phase == .approach && poolW.x > 40
        phase = .emerge; phaseTime = 0; push = 0; detached = false
        dropY.tune(k: 520, zeta: 0.72); poolH.tune(k: 380, zeta: 0.62); restoreDropSize()
        if !carry { poolX.snap(x); poolW.snap(40); poolH.snap(2) }
        dropX.snap(x); dropY.snap(-14); dropW.snap(20); dropH.snap(20)
        rippleS.snap(0)
        followCursor()
    }

    private func restoreDropSize() { dropW.tune(k: 240, zeta: 0.78); dropH.tune(k: 380, zeta: 0.6) }

    /// Receive shape as a function of the cursor alone, never of elapsed time: while the cursor
    /// stays near the surface the liquid holds; pulling it away stretches the swell (fast at first,
    /// then stiffening), thins the neck and elongates the bead, until it pinches off.
    private func followCursor() {
        let e = max(0, Double(cursor.y))
        if !detached && e > Self.pinch {
            detached = true; detachTime = phaseTime
            poolH.tune(k: 420, zeta: 0.38)                 // the surface snaps back and wobbles
            dropW.tune(k: 900, zeta: 0.9); dropH.tune(k: 900, zeta: 0.9)
            rippleOff.snap(8); rippleOff.target = 90
            rippleS.snap(7); rippleS.target = 0
        }
        dropX.target = Double(cursor.x)
        poolX.target = Double(cursor.x)
        if !detached {
            let s = min(1, e / Self.pinch)
            let rise = 1 - (1 - s) * (1 - s)
            poolW.target = 250 - 90 * s * s
            poolH.target = 6 + 16 * rise
            let r = 15 + 3 * (1 - s)
            dropW.target = 2 * r * (1 - 0.18 * s)
            dropH.target = 2 * r * (1 + 0.45 * s)
            dropY.target = e - 6 - 4 * s
            blend = 18 - 8 * s
        } else {
            // Beyond the surface: the bead rides the cursor and dissolves as it travels on.
            let far = max(0, min(1, (e - Self.pinch) / 30))
            let fade = max(far, min(1, (phaseTime - detachTime) / 0.18))
            let d = 30 * (1 - fade)
            dropW.target = d; dropH.target = d * 1.1
            dropY.target = e - 6
            poolW.target = 0; poolH.target = 0
            blend = 10
        }
    }

    /// Advances the motion; returns false once nothing is left to draw.
    func step(_ dt: Double) -> Bool {
        phaseTime += dt
        switch phase {
        case .absorb:
            if phaseTime > 0.16 { poolW.target = 0; poolH.target = 0; dropW.target = 0; dropH.target = 0 }
        case .emerge:
            followCursor()
        default: break
        }
        var me = self
        for s in all { me[keyPath: s].step(dt) }
        if phase != .approach && phase != .idle && phaseTime > 0.2 && empty { phase = .idle }
        return phase != .idle
    }

    var settled: Bool { all.allSatisfy { self[keyPath: $0].settled } }

    var field: LiquidField {
        var f = LiquidField()
        f.poolX = poolX.x; f.poolW = max(0, poolW.x); f.poolH = max(0, poolH.x)
        f.rippleOff = rippleOff.x; f.rippleS = max(0, rippleS.x)
        // Moving along the edge smears the bead in the direction of travel (volume-preserving).
        let smear = min(0.35, abs(dropX.v) / 900)
        f.dropX = dropX.x; f.dropY = dropY.x
        f.dropW = max(0, dropW.x) * (1 + smear); f.dropH = max(0, dropH.x) * (1 - 0.4 * smear)
        f.blend = blend
        return f
    }
}

/// The liquid's shape as a signed distance field (points; x along the edge, y in from it; negative
/// inside). The lens is a height field with a (1-u^2)^2 profile - long, gentle shoulders - and the
/// bead an ellipse, smooth-unioned so the two neck together like liquid.
private struct LiquidField {
    var poolX = 0.0, poolW = 0.0, poolH = 0.0
    var rippleOff = 0.0, rippleS = 0.0
    var dropX = 0.0, dropY = 0.0, dropW = 0.0, dropH = 0.0
    var blend = 18.0

    @inline(__always) private func bump(_ x: Double, _ cx: Double, _ halfW: Double, _ h: Double) -> (Double, Double) {
        guard halfW > 0.5, h > 0.05 else { return (0, 0) }
        let u = (x - cx) / halfW
        if abs(u) >= 1 { return (0, 0) }
        let a = 1 - u * u
        return (h * a * a, h * 2 * a * (-2 * u) / halfW)           // height, slope
    }

    func distance(_ x: Double, _ y: Double) -> Double {
        var (h, dh) = bump(x, poolX, poolW / 2, poolH)
        if rippleS > 0.3 {
            for side in [-1.0, 1.0] {
                let r = bump(x, poolX + side * rippleOff, rippleS * 1.6, rippleS * 0.45)
                if r.0 > h { h = r.0; dh = r.1 }
            }
        }
        var d = h > 0.05 ? (y - h) / sqrt(1 + dh * dh) : (y < 0 ? y : max(y, 0.5) + 40)
        if dropW > 0.8 && dropH > 0.8 {
            let rx = dropW / 2, ry = dropH / 2
            let q = hypot((x - dropX) / rx, (y - dropY) / ry)
            let dd = (q - 1) * min(rx, ry)
            let k = blend
            let m = max(k - abs(d - dd), 0) / k
            d = min(d, dd) - m * m * k / 4
        }
        return d
    }

    /// Area worth drawing as (along range, max inward), or nil when empty.
    func extent(padding: Double) -> (a0: Double, a1: Double, depth: Double)? {
        var a0 = Double.infinity, a1 = -Double.infinity, depth = 0.0
        if poolW > 1 && poolH > 0.1 {
            let half = max(poolW / 2, rippleS > 0.3 ? rippleOff + rippleS * 1.6 : 0)
            a0 = poolX - half; a1 = poolX + half; depth = max(poolH, rippleS)
        } else if rippleS > 0.3 {
            let half = rippleOff + rippleS * 1.6
            a0 = poolX - half; a1 = poolX + half; depth = rippleS
        }
        if dropW > 0.8 && dropH > 0.8 {
            a0 = min(a0, dropX - dropW / 2); a1 = max(a1, dropX + dropW / 2)
            depth = max(depth, dropY + dropH / 2)
        }
        guard a1 > a0, depth > 0 else { return nil }
        return (a0 - padding, a1 + padding, depth + padding)
    }
}

// MARK: - View

private final class DisplayLinkProxy: NSObject {
    weak var target: EdgeSurface?
    init(_ target: EdgeSurface) { self.target = target }
    @objc func tick() { target?.step() }
}

private final class EdgeSurface: NSView {
    let scene = LiquidScene()
    var edge: Edge = .bottom
    var onFinished: (() -> Void)?

    private let host = NSView()                 // clipped to the liquid by `maskLayer`
    private let glass: NSView
    private let maskLayer = CALayer()
    private let rimLayer = CALayer()
    private var maskBuf = [UInt8](), rimBuf = [UInt8]()
    private let rgb = CGColorSpaceCreateDeviceRGB()
    private var ticker: CADisplayLink?
    private var tickerProxy: DisplayLinkProxy?
    private var lastTickTime = 0.0
    private var dirty = true

    override init(frame: NSRect) {
        if #available(macOS 26.0, *) {
            let g = NSGlassEffectView()
            g.style = .clear
            g.tintColor = NSColor.white.withAlphaComponent(0.04)
            g.cornerRadius = 0
            glass = g
        } else {
            let v = NSVisualEffectView()
            v.material = .hudWindow; v.blendingMode = .behindWindow; v.state = .active
            glass = v
        }
        super.init(frame: frame)
        wantsLayer = true
        host.wantsLayer = true
        host.addSubview(glass)
        host.isHidden = true
        addSubview(host)
        host.layer?.mask = maskLayer
        host.layer?.addSublayer(rimLayer)        // above the glass, inside the clip
        rimLayer.zPosition = 10
    }
    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    /// Something changed: make sure frames are running.
    func kick() {
        dirty = true
        guard ticker == nil else { return }
        lastTickTime = CACurrentMediaTime()
        let proxy = DisplayLinkProxy(self)
        tickerProxy = proxy
        let link = displayLink(target: proxy, selector: #selector(DisplayLinkProxy.tick))
        link.add(to: .main, forMode: .common)
        ticker = link
        step()
    }

    fileprivate func step() {
        let now = CACurrentMediaTime()
        let dt = min(0.05, max(0.001, now - lastTickTime))
        lastTickTime = now
        guard scene.step(dt) else { finish(); return }
        let holding = scene.phase == .approach || (scene.phase == .emerge && !scene.detached)
        if holding && scene.settled && !dirty {
            // Resting in the zone: stop ticking until the cursor or phase changes.
            ticker?.invalidate(); ticker = nil; tickerProxy = nil
            return
        }
        dirty = false
        render()
    }

    private func finish() {
        ticker?.invalidate(); ticker = nil; tickerProxy = nil
        scene.reset()
        CATransaction.begin(); CATransaction.setDisableActions(true)
        host.isHidden = true; maskLayer.contents = nil; rimLayer.contents = nil
        CATransaction.commit()
        onFinished?()
    }

    /// View point -> (along, inward) for the active edge.
    @inline(__always) private func toField(_ vx: Double, _ vy: Double) -> (Double, Double) {
        let W = Double(bounds.width), H = Double(bounds.height)
        switch edge {
        case .bottom: return (vx, vy)
        case .top: return (vx, H - vy)
        case .left: return (H - vy, vx)
        case .right: return (H - vy, W - vx)
        }
    }

    private func viewRect(a0: Double, a1: Double, depth: Double) -> NSRect {
        let W = Double(bounds.width), H = Double(bounds.height)
        let r: NSRect
        switch edge {
        case .bottom: r = NSRect(x: a0, y: 0, width: a1 - a0, height: depth)
        case .top: r = NSRect(x: a0, y: H - depth, width: a1 - a0, height: depth)
        case .left: r = NSRect(x: 0, y: H - a1, width: depth, height: a1 - a0)
        case .right: r = NSRect(x: W - depth, y: H - a1, width: depth, height: a1 - a0)
        }
        return r.integral.intersection(bounds)
    }

    private func render() {
        let f = scene.field
        CATransaction.begin(); CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }
        guard let ext = f.extent(padding: 6) else { host.isHidden = true; return }
        let box = viewRect(a0: ext.a0, a1: ext.a1, depth: min(ext.depth, EdgeTransition.extent))
        guard box.width >= 1, box.height >= 1 else { host.isHidden = true; return }
        var scale = Double(window?.backingScaleFactor ?? 1)
        if Double(box.width * box.height) * scale * scale > 220_000 { scale = 1 }
        host.isHidden = false
        host.frame = box
        glass.frame = host.bounds.insetBy(dx: -40, dy: -40)   // its own rim stays outside the clip
        maskLayer.frame = host.bounds
        rimLayer.frame = host.bounds
        maskLayer.contentsScale = scale
        rimLayer.contentsScale = scale
        let w = max(1, Int((Double(box.width) * scale).rounded())), h = max(1, Int((Double(box.height) * scale).rounded()))
        if maskBuf.count < w * h * 4 { maskBuf = [UInt8](repeating: 0, count: w * h * 4); rimBuf = maskBuf }
        // Glisse's rim, measured off iOS: a line brightest at the very edge and gone ~1.2px in,
        // a soft glow a fifth as bright inside it, lit from the upper left with a weaker echo
        // from the lower right.
        let lx = -0.55, ly = 0.83
        let px = 1 / scale
        let ox = Double(box.minX), oy = Double(box.minY)
        let dist: (Double, Double) -> Double = { vx, vy in
            let (a, n) = self.toField(vx, vy)
            return f.distance(a, n)
        }
        maskBuf.withUnsafeMutableBufferPointer { mask in
            rimBuf.withUnsafeMutableBufferPointer { rim in
                for j in 0..<h {
                    let vy = oy + (Double(h - 1 - j) + 0.5) * px
                    for i in 0..<w {
                        let vx = ox + (Double(i) + 0.5) * px
                        let d = dist(vx, vy)
                        let a = max(0, min(1, 0.5 - d / px))
                        let o = (j * w + i) * 4
                        let mv = UInt8(a * 255)
                        mask[o] = mv; mask[o + 1] = mv; mask[o + 2] = mv; mask[o + 3] = mv
                        var r = 0.0
                        if d < 0.5 && d > -6 {
                            let gx = dist(vx + 0.5, vy) - dist(vx - 0.5, vy)
                            let gy = dist(vx, vy + 0.5) - dist(vx, vy - 0.5)
                            let gl = max(1e-6, hypot(gx, gy))
                            let dot = (gx * lx + gy * ly) / gl
                            let key = max(0, dot), echo = max(0, -dot) * 0.45
                            let line = exp(-pow((d + 0.45) / 0.65, 2))
                            let glow = 0.2 * exp(-pow((d + 2.6) / 2.2, 2))
                            r = min(1, (line + glow) * (0.18 + 0.82 * (key + echo)) * 0.85) * a
                        }
                        let v = UInt8(r * 255)
                        rim[o] = v; rim[o + 1] = v; rim[o + 2] = v; rim[o + 3] = v
                    }
                }
            }
        }
        maskLayer.contents = image(maskBuf, w, h)
        rimLayer.contents = image(rimBuf, w, h)
    }

    private func image(_ buf: [UInt8], _ w: Int, _ h: Int) -> CGImage? {
        let data = Data(buf[0..<(w * h * 4)]) as CFData
        guard let p = CGDataProvider(data: data) else { return nil }
        return CGImage(width: w, height: h, bitsPerComponent: 8, bitsPerPixel: 32, bytesPerRow: w * 4,
                       space: rgb, bitmapInfo: CGBitmapInfo(rawValue: CGImageAlphaInfo.premultipliedLast.rawValue),
                       provider: p, decode: nil, shouldInterpolate: true, intent: .defaultIntent)
    }
}
