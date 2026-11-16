import AppKit
import QuartzCore
import InputShareCore

/// Smooth 120Hz edge visual feedback:
/// - Sender (cursor leaving Mac): thin luminous edge absorb glow driven by push distance.
/// - Receiver (cursor arriving onto Mac): nonlinear frosted-gray teardrop driven 1:1 by how far the cursor emerged.
final class EdgeTransition {
    private var panel: NSPanel?
    private let surface = EdgeSurface(frame: .zero)
    private var activeEdge: Edge = .right

    var isReceiving: Bool { surface.isReceiving }

    func sending(screen: MacScreen, edge: Edge, point: Point, progress: Double, direction: Point = Point(0, 0)) {
        prepare(screen: screen, edge: edge, point: point)
        surface.updateSending(progress: progress, direction: direction)
    }

    func sent() {
        guard panel?.isVisible == true else { return }
        surface.finishSending()
    }

    func cancelSending() {
        guard panel?.isVisible == true else { return }
        surface.cancelSending()
    }

    func returned(screen: MacScreen, edge: Edge, point: Point, direction: Point = Point(0, 0)) {
        prepare(screen: screen, edge: edge, point: point)
        surface.beginReceive(direction: direction)
    }

    func updateReceive(screen: MacScreen, point: Point, direction: Point) {
        guard surface.isReceiving else { return }
        let r = screen.bounds
        surface.contact = NSPoint(x: point.x - r.x, y: r.height - (point.y - r.y))
        let emerged: Double
        switch activeEdge {
        case .bottom: emerged = max(0, r.maxY - point.y - 3)
        case .top: emerged = max(0, point.y - r.y - 3)
        case .right: emerged = max(0, r.maxX - point.x - 3)
        case .left: emerged = max(0, point.x - r.x - 3)
        }
        surface.updateReceive(emerged: emerged, direction: direction)
    }

    func dismiss() {
        guard panel?.isVisible == true else { return }
        surface.dismiss()
    }

    // Compatibility shims for preview/legacy call sites.
    func contact(screen: MacScreen, edge: Edge, point: Point, progress: Double, direction: Point = Point(0, 0)) {
        sending(screen: screen, edge: edge, point: point, progress: progress, direction: direction)
    }
    func entering() {}
    func entered() { sent() }

    private func prepare(screen: MacScreen, edge: Edge, point: Point) {
        let r = screen.bounds, primaryHeight = CGDisplayBounds(CGMainDisplayID()).height
        let y = primaryHeight - r.maxY
        let extent = 110.0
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
        }
        let edgeChanged = edge != activeEdge || panel!.frame != frame
        activeEdge = edge
        panel!.setFrame(frame, display: false)
        surface.frame = NSRect(origin: .zero, size: frame.size)
        surface.edge = edge
        surface.contact = NSPoint(x: point.x - r.x, y: r.height - (point.y - r.y))
        if edgeChanged || !panel!.isVisible { surface.resetState() }
        surface.onFinished = { [weak p = panel] in p?.orderOut(nil) }
        panel!.alphaValue = 1
        panel!.orderFrontRegardless()
    }
}

private final class EdgeSurface: NSView {
    private enum Mode {
        case idle
        case sending
        case sendRelease
        case sendCancel
        case receiveEmerge
    }

    var edge: Edge = .right
    var contact = NSPoint.zero
    var onFinished: (() -> Void)?
    var isReceiving: Bool { mode == .receiveEmerge }

    private let glass = NSVisualEffectView()
    private let maskLayer = CAShapeLayer()
    private let tintLayer = CAShapeLayer()
    private let glowLayer = CAGradientLayer()
    private let rimLayer = CAShapeLayer()
    private let arrowLayer = CAShapeLayer()

    private let extent = 110.0
    private let emergeSpan = 135.0
    private var mode: Mode = .idle
    private var ticker: Timer?
    private var idleSleepTimer: Timer?
    private var modeStartTime = 0.0
    private var lastTickTime = 0.0
    private var lastMotionTime = 0.0

    // Interpolated animation state
    private var targetAlong = 0.0
    private var along = 0.0
    private var targetTilt = 0.0
    private var tilt = 0.0
    private var targetGlow = 0.0
    private var glow = 0.0
    private var releaseStartGlow = 0.0
    private var targetE = 0.0
    private var visualE = 0.0
    private var detached = false
    private var lastEmerged = 0.0
    private var directionVec = Point(0, 0)

    override init(frame: NSRect) {
        super.init(frame: frame)
        wantsLayer = true
        glass.material = .hudWindow
        glass.appearance = NSAppearance(named: .aqua)
        glass.blendingMode = .behindWindow
        glass.state = .active
        glass.wantsLayer = true
        glass.layer?.mask = maskLayer
        addSubview(glass)

        tintLayer.fillColor = NSColor(white: 0.78, alpha: 0.36).cgColor
        glass.layer?.addSublayer(tintLayer)

        glowLayer.colors = [
            NSColor(white: 0.60, alpha: 0.68).cgColor,
            NSColor(white: 0.92, alpha: 0.52).cgColor,
            NSColor(white: 0.80, alpha: 0.0).cgColor,
        ]
        glowLayer.locations = [0.0, 0.30, 1.0]
        glass.layer?.addSublayer(glowLayer)

        rimLayer.fillColor = nil
        rimLayer.strokeColor = NSColor.white.withAlphaComponent(0.36).cgColor
        rimLayer.lineWidth = 1.0
        glass.layer?.addSublayer(rimLayer)

        arrowLayer.fillColor = nil
        arrowLayer.strokeColor = NSColor(white: 0.16, alpha: 0.92).cgColor
        arrowLayer.lineWidth = 3.0
        arrowLayer.lineCap = .round
        arrowLayer.lineJoin = .round
        arrowLayer.zPosition = 10
        arrowLayer.bounds = NSRect(x: -16, y: -16, width: 32, height: 32)
        arrowLayer.path = Self.makeArrowPath()
        glass.layer?.addSublayer(arrowLayer)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }
    deinit { ticker?.invalidate(); idleSleepTimer?.invalidate() }

    func resetState() {
        ticker?.invalidate(); ticker = nil
        idleSleepTimer?.invalidate(); idleSleepTimer = nil
        mode = .idle
        glow = 0; targetGlow = 0; tilt = 0; targetTilt = 0
        targetE = 0; visualE = 0; detached = false; lastEmerged = 0
        along = targetAlong
        clearLayers()
    }

    func updateSending(progress: Double, direction: Point) {
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        let pos = max(120.0, min(length - 120.0, vertical ? contact.y : contact.x))
        if mode != .sending { along = pos }
        targetAlong = pos
        targetTilt = normalizedTilt(direction: direction, vertical: vertical)
        targetGlow = easeOutCubic(min(1, max(0, progress)))
        directionVec = direction
        lastMotionTime = CACurrentMediaTime()
        if mode != .sending {
            mode = .sending
            modeStartTime = lastMotionTime
        }
        ensureTicker()
    }

    func finishSending() {
        guard mode == .sending || mode == .sendCancel else { return }
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            stopAndFinish(); return
        }
        releaseStartGlow = max(glow, 0.55)
        mode = .sendRelease
        modeStartTime = CACurrentMediaTime()
        ensureTicker()
    }

    func dismiss() { stopAndFinish() }

    func cancelSending() {
        if DesktopBuild.standalone && mode == .receiveEmerge {stopAndFinish();return}
        guard mode == .sending else { return }
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            stopAndFinish(); return
        }
        releaseStartGlow = glow
        mode = .sendCancel
        modeStartTime = CACurrentMediaTime()
        ensureTicker()
    }

    func beginReceive(direction: Point) {
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        along = max(118.0, min(length - 118.0, vertical ? contact.y : contact.x))
        targetAlong = along
        directionVec = direction
        tilt = normalizedTilt(direction: direction, vertical: vertical)
        targetTilt = tilt
        mode = .receiveEmerge
        modeStartTime = CACurrentMediaTime()
        lastTickTime = modeStartTime
        lastMotionTime = modeStartTime
        lastEmerged = 0
        detached = false
        visualE = 0
        targetE = 0.08
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            renderReceive(bulge: DesktopBuild.standalone ? 18 : 50, skew: DesktopBuild.standalone ? 0 : tilt * 24, bodyAlpha: 0.9, arrowInward: 22, arrowAlpha: DesktopBuild.standalone ? 0 : 1)
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.14) { [weak self] in self?.stopAndFinish() }
            return
        }
        renderReceive(bulge: 0, skew: 0, bodyAlpha: 0, arrowInward: 0, arrowAlpha: 0)
        ensureTicker()
    }

    func updateReceive(emerged: Double, direction: Point) {
        guard mode == .receiveEmerge else { return }
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        if visualE < 0.55 && !DesktopBuild.standalone {
            targetAlong = max(118.0, min(length - 118.0, vertical ? contact.y : contact.x))
            if hypot(direction.x, direction.y) > 0.3 {
                directionVec = direction
                targetTilt = normalizedTilt(direction: direction, vertical: vertical)
            }
        }
        let nextE = min(1.0, max(0.0, emerged / emergeSpan))
        if detached {
            targetE = 1.0
        } else {
            targetE = max(0.05, nextE)
            if nextE >= 0.88 { detached = true; targetE = 1.0 }
        }
        if hypot(direction.x, direction.y) > 0.15 || abs(emerged - lastEmerged) > 0.2 {
            lastMotionTime = CACurrentMediaTime()
        }
        lastEmerged = emerged
        idleSleepTimer?.invalidate(); idleSleepTimer = nil
        ensureTicker()
    }

    private func ensureTicker() {
        idleSleepTimer?.invalidate(); idleSleepTimer = nil
        guard ticker == nil else { return }
        lastTickTime = CACurrentMediaTime()
        let timer = Timer(timeInterval: 1.0 / 120.0, repeats: true) { [weak self] _ in self?.step() }
        RunLoop.main.add(timer, forMode: .common)
        ticker = timer
    }

    private func pauseUntilIdleFade(delay: TimeInterval) {
        ticker?.invalidate(); ticker = nil
        idleSleepTimer?.invalidate()
        let timer = Timer(timeInterval: max(0.01, delay), repeats: false) { [weak self] _ in
            guard let self, self.mode == .receiveEmerge else { return }
            self.ensureTicker()
        }
        RunLoop.main.add(timer, forMode: .common)
        idleSleepTimer = timer
    }

    private func step() {
        let now = CACurrentMediaTime()
        let dt = min(0.05, max(0.001, now - lastTickTime))
        lastTickTime = now
        let elapsed = now - modeStartTime

        switch mode {
        case .idle:
            stopAndFinish()
        case .sending:
            let alpha = 1.0 - exp(-28.0 * dt)
            along += (targetAlong - along) * alpha
            tilt += (targetTilt - tilt) * alpha
            glow += (targetGlow - glow) * alpha
            let settled = abs(targetAlong - along) < 0.02 && abs(targetTilt - tilt) < 0.002 && abs(targetGlow - glow) < 0.002
            if settled { along = targetAlong; tilt = targetTilt; glow = targetGlow }
            let depth = 10.5 * easeOutCubic(glow)
            let halfSpan = 128.0 - 16.0 * glow
            renderGlow(along: along, halfSpan: halfSpan, depth: depth, skew: tilt * 20.0, intensity: glow)
            if settled { ticker?.invalidate(); ticker = nil }
        case .sendRelease:
            let duration = 0.18
            let t = min(1.0, elapsed / duration)
            let ease = easeOutCubic(t)
            let fade = pow(1.0 - t, 2.2)
            let depth = (2.0 + 9.0 * releaseStartGlow) * (1.0 - ease * 0.92)
            let halfSpan = 114.0 - 46.0 * ease
            let drift = tilt * 28.0 * ease
            renderGlow(along: along + drift, halfSpan: max(28.0, halfSpan), depth: max(0.5, depth), skew: tilt * 24.0, intensity: releaseStartGlow * fade)
            if t >= 1.0 { stopAndFinish() }
        case .sendCancel:
            let duration = 0.14
            let t = min(1.0, elapsed / duration)
            let fade = pow(1.0 - t, 2.0)
            let depth = 10.5 * easeOutCubic(releaseStartGlow) * fade
            renderGlow(along: along, halfSpan: 120.0, depth: max(0.2, depth), skew: tilt * 18.0, intensity: releaseStartGlow * fade)
            if t >= 1.0 { stopAndFinish() }
        case .receiveEmerge:
            if DesktopBuild.standalone {
                let t = min(1.0,elapsed/0.32)
                let bulge = 24.0 * sin(.pi*t)
                renderReceive(bulge:bulge,skew:0,bodyAlpha:0.75*(1-t),arrowInward:0,arrowAlpha:0)
                if t >= 1 {stopAndFinish()}
                return
            }
            let follow = 1.0 - exp(-28.0 * dt)
            along += (targetAlong - along) * follow
            tilt += (targetTilt - tilt) * follow

            let desiredE = detached ? 1.0 : targetE
            if desiredE >= visualE {
                let maxAdvance = dt / 0.22
                visualE += min(maxAdvance, (desiredE - visualE) * follow)
            } else if visualE < 0.65 {
                visualE += (desiredE - visualE) * (1.0 - exp(-20.0 * dt))
            }

            let idleAge = now - lastMotionTime
            let idleFade = idleAge > 1.3 ? max(0.0, 1.0 - (idleAge - 1.3) / 0.35) : 1.0

            let peakPos = 0.36
            let peakBulge = 60.0
            let bulge: Double
            let bodyAlpha: Double
            let arrowInward: Double
            let arrowAlpha: Double
            if visualE <= peakPos {
                let u = visualE / peakPos
                bulge = peakBulge * easeOutQuart(u)
                bodyAlpha = (0.25 + 0.75 * easeOutCubic(min(1.0, u / 0.25))) * idleFade
                arrowAlpha = min(1.0, max(0.0, (bulge - 14.0) / 20.0)) * idleFade
                arrowInward = bulge * (0.34 + 0.16 * easeOutCubic(u))
            } else {
                let u = (visualE - peakPos) / (1.0 - peakPos)
                bulge = peakBulge * (1.0 - easeInOutCubic(u))
                let fadeT = min(1.0, max(0.0, (u - 0.15) / 0.85))
                bodyAlpha = (1.0 - smoothstep(fadeT)) * idleFade
                let arrowFade = min(1.0, u / 0.55)
                arrowAlpha = (1.0 - smoothstep(arrowFade)) * idleFade
                arrowInward = max(0.0, bulge * 0.50 + 16.0 * easeOutCubic(arrowFade))
            }
            renderReceive(bulge: bulge, skew: tilt * 26.0 * (bulge / peakBulge), bodyAlpha: bodyAlpha, arrowInward: arrowInward, arrowAlpha: arrowAlpha)
            if visualE >= 0.992 || idleFade <= 0.01 {
                stopAndFinish()
            } else if idleAge < 1.3 && abs(targetAlong - along) < 0.02 && abs(targetTilt - tilt) < 0.002 && abs(desiredE - visualE) < 0.001 {
                pauseUntilIdleFade(delay: 1.305 - idleAge)
            }
        }
    }

    private func stopAndFinish() {
        ticker?.invalidate(); ticker = nil
        idleSleepTimer?.invalidate(); idleSleepTimer = nil
        mode = .idle
        glow = 0; visualE = 0; targetE = 0; detached = false
        clearLayers()
        onFinished?()
    }

    private func clearLayers() {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        maskLayer.path = nil; tintLayer.path = nil; rimLayer.path = nil
        arrowLayer.opacity = 0; glowLayer.opacity = 0; rimLayer.opacity = 0; tintLayer.opacity = 0
        CATransaction.commit()
    }

    private func updateGlassFrame() {
        if glass.frame != bounds { glass.frame = bounds }
    }

    private func renderGlow(along center: Double, halfSpan: Double, depth: Double, skew: Double, intensity: Double) {
        updateGlassFrame()
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        let clampedAlong = max(halfSpan + 4, min(length - halfSpan - 4, center))
        let path = bumpPath(along: clampedAlong, halfSpan: halfSpan, bulge: depth, skew: skew)

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        maskLayer.frame = glass.bounds; maskLayer.path = path
        tintLayer.frame = glass.bounds; tintLayer.path = path
        tintLayer.opacity = Float(0.55 * intensity)

        glowLayer.frame = glowRect(along: clampedAlong, halfSpan: halfSpan, depth: depth)
        configureGlowPoints()
        glowLayer.opacity = Float(min(1.0, intensity))

        rimLayer.frame = glass.bounds; rimLayer.path = path
        rimLayer.opacity = Float(0.75 * intensity)
        arrowLayer.opacity = 0
        CATransaction.commit()
    }

    private func renderReceive(bulge: Double, skew: Double, bodyAlpha: Double, arrowInward: Double, arrowAlpha: Double) {
        updateGlassFrame()
        let fillPath = bulge > 0.2 ? bumpPath(along: along, halfSpan: DesktopBuild.standalone ? 44.0 : 110.0, bulge: bulge, skew: skew, closed: true) : nil
        let rimPath = bulge > 0.2 ? bumpPath(along: along, halfSpan: DesktopBuild.standalone ? 44.0 : 110.0, bulge: bulge, skew: skew, closed: false) : nil
        let angle = arrowAngle(vx: directionVec.x, vy: -directionVec.y)

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        glass.wantsLayer = true
        glass.layer?.masksToBounds = true
        maskLayer.frame = glass.bounds; maskLayer.path = fillPath
        tintLayer.frame = glass.bounds; tintLayer.path = fillPath
        tintLayer.opacity = Float(bodyAlpha)
        glowLayer.opacity = 0
        rimLayer.frame = glass.bounds; rimLayer.path = rimPath
        rimLayer.opacity = Float(bodyAlpha)

        arrowLayer.position = local(arrowInward, along + skew * 0.65)
        arrowLayer.transform = CATransform3DMakeRotation(angle, 0, 0, 1)
        arrowLayer.opacity = Float(arrowAlpha * bodyAlpha)
        CATransaction.commit()
    }

    private func glowRect(along: Double, halfSpan: Double, depth: Double) -> NSRect {
        let d = max(2.0, depth + 2.0)
        switch edge {
        case .right: return NSRect(x: extent - d, y: along - halfSpan, width: d, height: halfSpan * 2)
        case .left: return NSRect(x: 0, y: along - halfSpan, width: d, height: halfSpan * 2)
        case .top: return NSRect(x: along - halfSpan, y: extent - d, width: halfSpan * 2, height: d)
        case .bottom: return NSRect(x: along - halfSpan, y: 0, width: halfSpan * 2, height: d)
        }
    }

    private func configureGlowPoints() {
        switch edge {
        case .right: glowLayer.startPoint = CGPoint(x: 1, y: 0.5); glowLayer.endPoint = CGPoint(x: 0, y: 0.5)
        case .left: glowLayer.startPoint = CGPoint(x: 0, y: 0.5); glowLayer.endPoint = CGPoint(x: 1, y: 0.5)
        case .top: glowLayer.startPoint = CGPoint(x: 0.5, y: 1); glowLayer.endPoint = CGPoint(x: 0.5, y: 0)
        case .bottom: glowLayer.startPoint = CGPoint(x: 0.5, y: 0); glowLayer.endPoint = CGPoint(x: 0.5, y: 1)
        }
    }

    private func normalizedTilt(direction: Point, vertical: Bool) -> Double {
        let vx = direction.x, vy = -direction.y
        let raw = vertical ? (vy / max(1.0, abs(vx))) : (vx / max(1.0, abs(vy)))
        return min(0.85, max(-0.85, raw))
    }

    private func bumpPath(along: Double, halfSpan: Double, bulge: Double, skew: Double, closed: Bool = true) -> CGPath {
        let s0 = along - halfSpan
        let s1 = along + halfSpan
        let peak = along + skew
        let path = CGMutablePath()
        if closed {
            // Extend 2pt past the screen edge (clipped by glass bounds) so subpixel AA stays solid against the bezel.
            path.move(to: local(-2, s0))
            path.addLine(to: local(0, s0))
        } else {
            path.move(to: local(0, s0))
        }
        path.addCurve(to: local(bulge, peak), control1: local(0, lerp(s0, peak, 0.42)), control2: local(bulge, lerp(s0, peak, 0.65)))
        path.addCurve(to: local(0, s1), control1: local(bulge, lerp(peak, s1, 0.35)), control2: local(0, lerp(peak, s1, 0.58)))
        if closed {
            path.addLine(to: local(-2, s1))
            path.closeSubpath()
        }
        return path
    }

    private static func makeArrowPath() -> CGPath {
        let p = CGMutablePath()
        p.move(to: CGPoint(x: -8.5, y: 0))
        p.addLine(to: CGPoint(x: 8.5, y: 0))
        p.move(to: CGPoint(x: 2.0, y: 6.5))
        p.addLine(to: CGPoint(x: 8.5, y: 0))
        p.addLine(to: CGPoint(x: 2.0, y: -6.5))
        return p
    }

    private func arrowAngle(vx: Double, vy: Double) -> Double {
        let speed = hypot(vx, vy)
        let normX = speed > 0.2 ? vx / speed : 0
        let normY = speed > 0.2 ? vy / speed : 0
        let clampTangent = { (v: Double) in min(0.75, max(-0.75, v)) }
        switch edge {
        case .right: return atan2(clampTangent(normY), -1.0)
        case .left: return atan2(clampTangent(normY), 1.0)
        case .top: return atan2(-1.0, clampTangent(normX))
        case .bottom: return atan2(1.0, clampTangent(normX))
        }
    }

    private func local(_ inward: Double, _ along: Double) -> CGPoint {
        switch edge {
        case .right: return CGPoint(x: extent - inward, y: along)
        case .left: return CGPoint(x: inward, y: along)
        case .top: return CGPoint(x: along, y: extent - inward)
        case .bottom: return CGPoint(x: along, y: inward)
        }
    }

    private func lerp(_ a: Double, _ b: Double, _ t: Double) -> Double { a + (b - a) * t }
    private func easeOutCubic(_ t: Double) -> Double { 1.0 - pow(1.0 - t, 3.0) }
    private func easeOutQuart(_ t: Double) -> Double { 1.0 - pow(1.0 - t, 4.0) }
    private func easeInOutCubic(_ t: Double) -> Double { t < 0.5 ? 4 * t * t * t : 1 - pow(-2 * t + 2, 3) / 2 }
    private func smoothstep(_ t: Double) -> Double { let x = min(1, max(0, t)); return x * x * (3 - 2 * x) }
}
