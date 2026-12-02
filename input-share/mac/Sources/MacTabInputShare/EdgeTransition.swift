import AppKit
import QuartzCore
import InputShareCore

/// Smooth 120Hz edge visual feedback with unified "Luminous Portal Seam & Fluid Spill" language:
/// - Sender (cursor leaving Mac): luminous portal aperture + outward double-chevron + zip-close.
/// - Receiver (cursor arriving onto Mac): wide soft luminous wave arch + inward double-chevron.
/// Both directions render purely with lightweight CALayers (zero behind-window NSVisualEffectView blur cost).
final class EdgeTransition {
    private var panel: NSPanel?
    private let surface = EdgeSurface(frame: .zero)
    private var activeEdge: Edge = .right
    private var activeScreen: MacScreen?
    private var cachedPrimaryHeight = CGDisplayBounds(CGMainDisplayID()).height

    var isReceiving: Bool { surface.isReceiving }

    deinit {
        surface.resetState()
    }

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
        let s = activeScreen ?? screen
        let r = s.bounds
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
        if activeScreen?.id != screen.id || panel?.isVisible != true {
            cachedPrimaryHeight = CGDisplayBounds(CGMainDisplayID()).height
        }
        activeScreen = screen
        let r = screen.bounds, primaryHeight = cachedPrimaryHeight
        let y = primaryHeight - r.maxY
        let extent = 96.0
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
            surface.configureEdgeGeometry()
        }
        surface.edge = edge
        surface.contact = NSPoint(x: point.x - r.x, y: r.height - (point.y - r.y))
        if edgeChanged || !panel!.isVisible { surface.resetState() }
        if !panel!.isVisible { panel!.orderFrontRegardless() }
    }
}

private final class DisplayLinkProxy: NSObject {
    weak var target: EdgeSurface?
    init(_ target: EdgeSurface) { self.target = target }
    @objc func tick() { target?.step() }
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

    // Receive-tail / Receiver luminous wave layers (pure GPU CALayers, zero behind-window blur)
    private let waveShadowLayer = CAShapeLayer()
    private let waveContainerLayer = CALayer()
    private let waveMaskLayer = CAShapeLayer()
    private let waveGlowLayer = CAGradientLayer()
    private let waveRimLayer = CAShapeLayer()
    private let inwardChevronLayer = CAShapeLayer()

    // Sender portal aperture layers (pure GPU CALayers)
    private let slitShadowLayer = CAShapeLayer()
    private let slitContainerLayer = CALayer()
    private let slitMaskLayer = CAShapeLayer()
    private let slitGlowLayer = CAGradientLayer()
    private let slitRimLayer = CAShapeLayer()
    private let outwardChevronLayer = CAShapeLayer()

    private let extent = 96.0
    private let emergeSpan = 128.0
    private var mode: Mode = .idle
    private var ticker: CADisplayLink?
    private var tickerProxy: DisplayLinkProxy?
    private var idleSleepTimer: Timer?
    private var modeStartTime = 0.0
    private var lastTickTime = 0.0
    private var lastMotionTime = 0.0

    // Interpolated animation state
    private var sendState = EdgeSendState()
    private var targetAlong = 0.0
    private var along = 0.0
    private var targetTilt = 0.0
    private var tilt = 0.0
    private var targetE = 0.0
    private var visualE = 0.0
    private var detached = false
    private var lastEmerged = 0.0
    private var directionVec = Point(0, 0)

    override init(frame: NSRect) {
        super.init(frame: frame)
        wantsLayer = true

        // Receiver / tail wave layers: soft luminous ice-white spill with dark contrast rim
        waveShadowLayer.fillColor = nil
        waveShadowLayer.strokeColor = NSColor(calibratedRed: 0.04, green: 0.09, blue: 0.16, alpha: 0.26).cgColor
        waveShadowLayer.lineWidth = 3.0
        waveShadowLayer.zPosition = 8
        layer?.addSublayer(waveShadowLayer)

        waveContainerLayer.masksToBounds = true
        waveContainerLayer.mask = waveMaskLayer
        waveContainerLayer.zPosition = 10
        layer?.addSublayer(waveContainerLayer)

        waveGlowLayer.colors = [
            NSColor.white.withAlphaComponent(0.95).cgColor,
            NSColor(calibratedRed: 0.84, green: 0.93, blue: 1.0, alpha: 0.72).cgColor,
            NSColor(calibratedRed: 0.56, green: 0.82, blue: 1.0, alpha: 0.18).cgColor,
            NSColor(calibratedRed: 0.45, green: 0.76, blue: 1.0, alpha: 0.0).cgColor,
        ]
        waveGlowLayer.locations = [0.0, 0.32, 0.74, 1.0]
        waveContainerLayer.addSublayer(waveGlowLayer)

        waveRimLayer.fillColor = nil
        waveRimLayer.strokeColor = NSColor.white.withAlphaComponent(0.92).cgColor
        waveRimLayer.lineWidth = 1.5
        waveRimLayer.zPosition = 12
        layer?.addSublayer(waveRimLayer)

        inwardChevronLayer.fillColor = nil
        inwardChevronLayer.strokeColor = NSColor.white.withAlphaComponent(0.96).cgColor
        inwardChevronLayer.lineWidth = 2.0
        inwardChevronLayer.lineCap = .round
        inwardChevronLayer.lineJoin = .round
        inwardChevronLayer.shadowColor = NSColor(calibratedRed: 0.03, green: 0.08, blue: 0.18, alpha: 1.0).cgColor
        inwardChevronLayer.shadowOpacity = 0.65
        inwardChevronLayer.shadowRadius = 2.4
        inwardChevronLayer.shadowOffset = .zero
        inwardChevronLayer.zPosition = 14
        inwardChevronLayer.bounds = NSRect(x: -14, y: -14, width: 28, height: 28)
        inwardChevronLayer.path = Self.makeDoubleChevronPath()
        layer?.addSublayer(inwardChevronLayer)

        // Sender portal aperture layers: luminous ice-cyan/white bezel portal
        slitShadowLayer.fillColor = nil
        slitShadowLayer.strokeColor = NSColor(calibratedRed: 0.03, green: 0.09, blue: 0.18, alpha: 0.28).cgColor
        slitShadowLayer.lineWidth = 2.8
        slitShadowLayer.zPosition = 19
        layer?.addSublayer(slitShadowLayer)

        slitContainerLayer.masksToBounds = true
        slitContainerLayer.mask = slitMaskLayer
        slitContainerLayer.zPosition = 20
        layer?.addSublayer(slitContainerLayer)

        slitGlowLayer.colors = [
            NSColor.white.withAlphaComponent(0.98).cgColor,
            NSColor(calibratedRed: 0.80, green: 0.93, blue: 1.0, alpha: 0.78).cgColor,
            NSColor(calibratedRed: 0.44, green: 0.78, blue: 1.0, alpha: 0.0).cgColor,
        ]
        slitGlowLayer.locations = [0.0, 0.42, 1.0]
        slitContainerLayer.addSublayer(slitGlowLayer)

        slitRimLayer.fillColor = nil
        slitRimLayer.strokeColor = NSColor.white.withAlphaComponent(0.96).cgColor
        slitRimLayer.lineWidth = 1.6
        slitRimLayer.zPosition = 21
        layer?.addSublayer(slitRimLayer)

        outwardChevronLayer.fillColor = nil
        outwardChevronLayer.strokeColor = NSColor.white.withAlphaComponent(0.98).cgColor
        outwardChevronLayer.lineWidth = 2.0
        outwardChevronLayer.lineCap = .round
        outwardChevronLayer.lineJoin = .round
        outwardChevronLayer.shadowColor = NSColor(calibratedRed: 0.02, green: 0.07, blue: 0.16, alpha: 1.0).cgColor
        outwardChevronLayer.shadowOpacity = 0.72
        outwardChevronLayer.shadowRadius = 2.4
        outwardChevronLayer.shadowOffset = .zero
        outwardChevronLayer.zPosition = 22
        outwardChevronLayer.bounds = NSRect(x: -14, y: -14, width: 28, height: 28)
        outwardChevronLayer.path = Self.makeDoubleChevronPath()
        layer?.addSublayer(outwardChevronLayer)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }
    deinit { ticker?.invalidate(); idleSleepTimer?.invalidate() }

    func configureEdgeGeometry() {
        waveShadowLayer.frame = bounds
        waveContainerLayer.frame = bounds
        waveMaskLayer.frame = bounds
        waveRimLayer.frame = bounds
        slitShadowLayer.frame = bounds
        slitContainerLayer.frame = bounds
        slitMaskLayer.frame = bounds
        slitRimLayer.frame = bounds
    }

    func resetState() {
        ticker?.invalidate(); ticker = nil; tickerProxy = nil
        idleSleepTimer?.invalidate(); idleSleepTimer = nil
        mode = .idle
        sendState.reset()
        tilt = 0; targetTilt = 0
        targetE = 0; visualE = 0; detached = false; lastEmerged = 0
        along = targetAlong
        clearLayers()
    }

    func updateSending(progress: Double, direction: Point) {
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        let pos = max(0, min(length, vertical ? contact.y : contact.x))
        let nextTilt = normalizedTilt(direction: direction, vertical: vertical)
        let mag = hypot(direction.x, direction.y)
        directionVec = direction
        lastMotionTime = CACurrentMediaTime()
        idleSleepTimer?.invalidate(); idleSleepTimer = nil

        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            ticker?.invalidate(); ticker = nil; tickerProxy = nil
            mode = .sending
            modeStartTime = lastMotionTime
            renderSend(EdgeSendFrame(along: pos, halfSpan: 64, depth: 12.0, skew: 0, coreAlpha: 0.85, rimAlpha: 0.92, chevronOffset: 13, chevronAlpha: 0.85))
            return
        }

        let wasIdleOrStopped = mode == .idle || ticker == nil
        let immediate = sendState.beginOrUpdateSending(pos: pos, progress: progress, tilt: nextTilt, directionMagnitude: mag)
        if mode != .sending {
            mode = .sending
            modeStartTime = lastMotionTime
        }
        if wasIdleOrStopped {
            renderSend(immediate)
        }
        ensureTicker()
    }

    func finishSending() {
        guard mode == .sending || mode == .sendCancel else { return }
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            mode = .sendRelease
            let started = CACurrentMediaTime()
            modeStartTime = started
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.12) { [weak self] in
                guard let self, self.mode == .sendRelease, self.modeStartTime == started else { return }
                self.stopAndFinish()
            }
            return
        }
        sendState.finishSending()
        mode = .sendRelease
        modeStartTime = CACurrentMediaTime()
        ensureTicker()
    }

    func dismiss() { stopAndFinish() }

    func cancelSending() {
        if DesktopBuild.standalone && mode == .receiveEmerge { stopAndFinish(); return }
        guard mode == .sending || mode == .sendRelease else { return }
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            stopAndFinish(); return
        }
        let frame = sendState.cancelSending()
        if frame.finished {
            stopAndFinish(); return
        }
        mode = .sendCancel
        modeStartTime = CACurrentMediaTime()
        ensureTicker()
    }

    func beginReceive(direction: Point) {
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        let pos = max(0, min(length, vertical ? contact.y : contact.x))
        let canCarryTail = (mode == .sending || mode == .sendRelease || mode == .sendCancel)
            && sendState.current.tailBulge > 1.0
            && abs(pos - sendState.current.along) < 120.0
            && !DesktopBuild.standalone
            && !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion
        let carryBulge = canCarryTail ? sendState.current.tailBulge : 0.0
        sendState.reset()

        along = pos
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
        if carryBulge > 0.0 {
            let u = 1.0 - pow(max(0.0, 1.0 - min(0.85, carryBulge / 30.0)), 0.25)
            visualE = min(0.20, 0.34 * u)
            targetE = max(0.08, visualE + 0.04)
        } else {
            visualE = 0
            targetE = 0.08
        }
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            ticker?.invalidate(); ticker = nil; tickerProxy = nil
            renderReceive(bulge: 16, skew: 0, bodyAlpha: 0.9, chevronInward: 14, chevronAlpha: 0.85)
            let started = modeStartTime
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.14) { [weak self] in
                guard let self, self.isReceiving, self.modeStartTime == started else { return }
                self.stopAndFinish()
            }
            return
        }
        if carryBulge <= 0.0 {
            renderReceive(bulge: 0, skew: 0, bodyAlpha: 0, chevronInward: 0, chevronAlpha: 0)
        }
        ensureTicker()
    }

    func updateReceive(emerged: Double, direction: Point) {
        guard mode == .receiveEmerge, !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion else { return }
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        if visualE < 0.55 && !DesktopBuild.standalone {
            targetAlong = max(0, min(length, vertical ? contact.y : contact.x))
            if hypot(direction.x, direction.y) > 0.4 {
                directionVec = direction
                let nextTilt = normalizedTilt(direction: direction, vertical: vertical)
                targetTilt = targetTilt * 0.65 + nextTilt * 0.35
            }
        }
        let nextE = min(1.0, max(0.0, emerged / emergeSpan))
        if detached {
            targetE = 1.0
        } else {
            targetE = max(0.05, nextE)
            if nextE >= 0.86 { detached = true; targetE = 1.0 }
        }
        if hypot(direction.x, direction.y) > 0.2 || abs(emerged - lastEmerged) > 0.25 {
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
        let proxy = DisplayLinkProxy(self)
        tickerProxy = proxy
        let link = displayLink(target: proxy, selector: #selector(DisplayLinkProxy.tick))
        link.add(to: .main, forMode: .common)
        ticker = link
    }

    private func pauseUntilIdleFade(delay: TimeInterval) {
        ticker?.invalidate(); ticker = nil; tickerProxy = nil
        idleSleepTimer?.invalidate()
        let timer = Timer(timeInterval: max(0.01, delay), repeats: false) { [weak self] _ in
            guard let self, self.mode == .receiveEmerge else { return }
            self.ensureTicker()
        }
        RunLoop.main.add(timer, forMode: .common)
        idleSleepTimer = timer
    }

    fileprivate func step() {
        let now = CACurrentMediaTime()
        let dt = min(0.05, max(0.001, now - lastTickTime))
        lastTickTime = now

        switch mode {
        case .idle:
            stopAndFinish()
        case .sending:
            let frame = sendState.step(dt: dt)
            renderSend(frame)
            if sendState.isSettledInSending { ticker?.invalidate(); ticker = nil; tickerProxy = nil }
        case .sendRelease, .sendCancel:
            let frame = sendState.step(dt: dt)
            if frame.finished {
                stopAndFinish()
            } else {
                renderSend(frame)
            }
        case .receiveEmerge:
            if DesktopBuild.standalone {
                let elapsed = now - modeStartTime
                let t = min(1.0, elapsed / 0.30)
                let bulge = 22.0 * sin(.pi * t)
                renderReceive(bulge: bulge, skew: 0, bodyAlpha: 0.85 * (1 - t), chevronInward: 8 + 14 * t, chevronAlpha: 0.85 * (1 - t))
                if t >= 1 { stopAndFinish() }
                return
            }
            let follow = 1.0 - exp(-24.0 * dt)
            let tiltFollow = 1.0 - exp(-12.0 * dt)
            along += (targetAlong - along) * follow
            tilt += (targetTilt - tilt) * tiltFollow

            let desiredE = detached ? 1.0 : targetE
            if desiredE >= visualE {
                let maxAdvance = dt / 0.20
                visualE += min(maxAdvance, (desiredE - visualE) * follow)
            } else if visualE < 0.65 {
                visualE += (desiredE - visualE) * (1.0 - exp(-18.0 * dt))
            }

            let idleAge = now - lastMotionTime
            let idleFade = idleAge > 0.65 ? max(0.0, 1.0 - (idleAge - 0.65) / 0.25) : 1.0

            let peakPos = 0.34
            let peakBulge = 30.0
            let bulge: Double
            let bodyAlpha: Double
            let chevInward: Double
            let chevAlpha: Double
            if visualE <= peakPos {
                let u = visualE / peakPos
                bulge = peakBulge * easeOutQuart(u)
                bodyAlpha = (0.35 + 0.65 * easeOutCubic(min(1.0, u / 0.28))) * idleFade
                chevAlpha = min(1.0, max(0.0, (bulge - 7.0) / 14.0)) * idleFade
                chevInward = 5.0 + bulge * (0.42 + 0.14 * easeOutCubic(u))
            } else {
                let u = (visualE - peakPos) / (1.0 - peakPos)
                bulge = peakBulge * (1.0 - easeInOutCubic(u))
                let fadeT = min(1.0, max(0.0, (u - 0.12) / 0.88))
                bodyAlpha = (1.0 - smoothstep(fadeT)) * idleFade
                let chevFade = min(1.0, u / 0.58)
                chevAlpha = (1.0 - smoothstep(chevFade)) * idleFade
                chevInward = max(5.0, 5.0 + bulge * 0.56 + 15.0 * easeOutCubic(chevFade))
            }
            renderReceive(bulge: bulge, skew: tilt * 10.0 * (bulge / peakBulge), bodyAlpha: bodyAlpha, chevronInward: chevInward, chevronAlpha: chevAlpha)
            if visualE >= 0.992 || idleFade <= 0.01 {
                stopAndFinish()
            } else if idleAge < 0.65 && abs(targetAlong - along) < 0.02 && abs(targetTilt - tilt) < 0.002 && abs(desiredE - visualE) < 0.001 {
                pauseUntilIdleFade(delay: 0.655 - idleAge)
            }
        }
    }

    private func stopAndFinish() {
        ticker?.invalidate(); ticker = nil; tickerProxy = nil
        idleSleepTimer?.invalidate(); idleSleepTimer = nil
        mode = .idle
        sendState.reset()
        visualE = 0; targetE = 0; detached = false
        clearLayers()
        onFinished?()
    }

    private func clearLayers() {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        waveShadowLayer.path = nil; waveMaskLayer.path = nil; waveRimLayer.path = nil
        waveShadowLayer.opacity = 0; waveGlowLayer.opacity = 0; waveRimLayer.opacity = 0; inwardChevronLayer.opacity = 0
        slitShadowLayer.path = nil; slitMaskLayer.path = nil; slitRimLayer.path = nil
        slitShadowLayer.opacity = 0; slitGlowLayer.opacity = 0; slitRimLayer.opacity = 0; outwardChevronLayer.opacity = 0
        CATransaction.commit()
    }

    private func ensureBoundsSynced() {
        if waveContainerLayer.frame != bounds || slitContainerLayer.frame != bounds {
            configureEdgeGeometry()
        }
    }

    private func renderSend(_ frame: EdgeSendFrame) {
        ensureBoundsSynced()
        let vertical = edge == .left || edge == .right
        let length = vertical ? bounds.height : bounds.width
        let clampedAlong = max(0, min(length, frame.along))
        let hasTail = frame.tailBulge > 0.25 && frame.tailAlpha > 0.01
        let slitFillPath = frame.depth > 0.15 ? portalArchPath(along: clampedAlong, halfSpan: frame.halfSpan, bulge: frame.depth, skew: frame.skew, closed: true) : nil
        let slitRimPath = frame.depth > 0.15 ? portalArchPath(along: clampedAlong, halfSpan: frame.halfSpan, bulge: frame.depth, skew: frame.skew, closed: false) : nil
        let tailFillPath = hasTail ? portalArchPath(along: clampedAlong, halfSpan: 92.0, bulge: frame.tailBulge, skew: frame.skew, closed: true) : nil
        let tailRimPath = hasTail ? portalArchPath(along: clampedAlong, halfSpan: 92.0, bulge: frame.tailBulge, skew: frame.skew, closed: false) : nil

        CATransaction.begin()
        CATransaction.setDisableActions(true)

        if hasTail {
            waveShadowLayer.path = tailRimPath
            waveShadowLayer.opacity = Float(frame.tailAlpha)
            waveMaskLayer.path = tailFillPath
            waveGlowLayer.frame = glowRect(along: clampedAlong, halfSpan: 92.0, depth: max(2.0, frame.tailBulge + 3.0))
            configureGlowPoints(waveGlowLayer)
            waveGlowLayer.opacity = Float(frame.tailAlpha)
            waveRimLayer.path = tailRimPath
            waveRimLayer.opacity = Float(frame.tailAlpha)
        } else {
            waveShadowLayer.path = nil; waveShadowLayer.opacity = 0
            waveMaskLayer.path = nil; waveGlowLayer.opacity = 0
            waveRimLayer.path = nil; waveRimLayer.opacity = 0
        }
        inwardChevronLayer.opacity = 0

        slitShadowLayer.path = slitRimPath
        slitShadowLayer.opacity = Float(min(1.0, frame.coreAlpha))
        slitMaskLayer.path = slitFillPath
        slitGlowLayer.frame = glowRect(along: clampedAlong, halfSpan: frame.halfSpan, depth: max(2.0, frame.depth + 3.0))
        configureGlowPoints(slitGlowLayer)
        slitGlowLayer.opacity = Float(min(1.0, frame.coreAlpha))

        slitRimLayer.path = slitRimPath
        slitRimLayer.opacity = Float(min(1.0, frame.rimAlpha))

        if frame.chevronAlpha > 0.01 {
            let angle = outwardArrowAngle(vx: directionVec.x, vy: -directionVec.y)
            outwardChevronLayer.position = local(frame.chevronOffset, min(length, max(0, clampedAlong + frame.skew * 0.45)))
            outwardChevronLayer.transform = CATransform3DMakeRotation(angle, 0, 0, 1)
            outwardChevronLayer.opacity = Float(min(1.0, frame.chevronAlpha))
        } else {
            outwardChevronLayer.opacity = 0
        }
        CATransaction.commit()
    }

    private func renderReceive(bulge: Double, skew: Double, bodyAlpha: Double, chevronInward: Double, chevronAlpha: Double) {
        ensureBoundsSynced()
        let halfSpan = DesktopBuild.standalone ? 64.0 : 104.0
        if bulge > 0.2 && bodyAlpha > 0.01 {
            sendState.seedFromReceive(along: along, halfSpan: halfSpan, bulge: bulge, skew: skew, bodyAlpha: bodyAlpha)
        }
        let fillPath = bulge > 0.2 ? portalArchPath(along: along, halfSpan: halfSpan, bulge: bulge, skew: skew, closed: true) : nil
        let rimPath = bulge > 0.2 ? portalArchPath(along: along, halfSpan: halfSpan, bulge: bulge, skew: skew, closed: false) : nil
        let angle = inwardArrowAngle(vx: directionVec.x, vy: -directionVec.y)

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        waveShadowLayer.path = rimPath
        waveShadowLayer.opacity = Float(min(1.0, bodyAlpha))
        waveMaskLayer.path = fillPath
        waveGlowLayer.frame = glowRect(along: along, halfSpan: halfSpan, depth: max(2.0, bulge + 3.0))
        configureGlowPoints(waveGlowLayer)
        waveGlowLayer.opacity = Float(min(1.0, bodyAlpha))
        waveRimLayer.path = rimPath
        waveRimLayer.opacity = Float(min(1.0, bodyAlpha))

        slitShadowLayer.opacity = 0
        slitGlowLayer.opacity = 0
        slitRimLayer.opacity = 0
        outwardChevronLayer.opacity = 0

        let length = edge == .left || edge == .right ? bounds.height : bounds.width
        inwardChevronLayer.position = local(chevronInward, min(length, max(0, along + skew * 0.55)))
        inwardChevronLayer.transform = CATransform3DMakeRotation(angle, 0, 0, 1)
        inwardChevronLayer.opacity = Float(min(1.0, chevronAlpha * bodyAlpha))
        CATransaction.commit()
    }

    private func glowRect(along: Double, halfSpan: Double, depth: Double) -> NSRect {
        let d = max(2.0, depth)
        switch edge {
        case .right: return NSRect(x: extent - d, y: along - halfSpan, width: d, height: halfSpan * 2)
        case .left: return NSRect(x: 0, y: along - halfSpan, width: d, height: halfSpan * 2)
        case .top: return NSRect(x: along - halfSpan, y: extent - d, width: halfSpan * 2, height: d)
        case .bottom: return NSRect(x: along - halfSpan, y: 0, width: halfSpan * 2, height: d)
        }
    }

    private func configureGlowPoints(_ grad: CAGradientLayer) {
        switch edge {
        case .right: grad.startPoint = CGPoint(x: 1, y: 0.5); grad.endPoint = CGPoint(x: 0, y: 0.5)
        case .left: grad.startPoint = CGPoint(x: 0, y: 0.5); grad.endPoint = CGPoint(x: 1, y: 0.5)
        case .top: grad.startPoint = CGPoint(x: 0.5, y: 1); grad.endPoint = CGPoint(x: 0.5, y: 0)
        case .bottom: grad.startPoint = CGPoint(x: 0.5, y: 0); grad.endPoint = CGPoint(x: 0.5, y: 1)
        }
    }

    /// Damped directional tilt so horizontal wiggling along an edge never whips the crest side-to-side.
    private func normalizedTilt(direction: Point, vertical: Bool) -> Double {
        let vx = direction.x, vy = -direction.y
        let tangent = vertical ? vy : vx
        let normal = abs(vertical ? vx : vy)
        let denom = hypot(tangent, max(18.0, normal + 18.0))
        let raw = denom > 0.001 ? tangent / denom : 0.0
        return min(0.70, max(-0.70, raw))
    }

    /// Wide cosine-like bell arch (soft crest, no sharp triangle peak).
    private func portalArchPath(along: Double, halfSpan: Double, bulge: Double, skew: Double, closed: Bool = true) -> CGPath {
        let length = edge == .left || edge == .right ? bounds.height : bounds.width
        let peak = min(max(2.0, length - 2.0), max(min(2.0, length), along + skew))
        let s0 = min(peak - 16.0, along - halfSpan)
        let s1 = max(peak + 16.0, along + halfSpan)
        let path = CGMutablePath()
        if closed {
            path.move(to: local(-2, s0))
            path.addLine(to: local(0, s0))
        } else {
            path.move(to: local(0, s0))
        }
        path.addCurve(to: local(bulge, peak), control1: local(0, lerp(s0, peak, 0.34)), control2: local(bulge, lerp(s0, peak, 0.62)))
        path.addCurve(to: local(0, s1), control1: local(bulge, lerp(peak, s1, 0.38)), control2: local(0, lerp(peak, s1, 0.66)))
        if closed {
            path.addLine(to: local(-2, s1))
            path.closeSubpath()
        }
        return path
    }

    /// Clean nested double chevron pointing along +X.
    private static func makeDoubleChevronPath() -> CGPath {
        let p = CGMutablePath()
        // Leading chevron
        p.move(to: CGPoint(x: -1.5, y: 5.0))
        p.addLine(to: CGPoint(x: 4.5, y: 0))
        p.addLine(to: CGPoint(x: -1.5, y: -5.0))
        // Trailing subtle chevron
        p.move(to: CGPoint(x: -6.5, y: 3.8))
        p.addLine(to: CGPoint(x: -1.8, y: 0))
        p.addLine(to: CGPoint(x: -6.5, y: -3.8))
        return p
    }

    private func inwardArrowAngle(vx: Double, vy: Double) -> Double {
        let speed = hypot(vx, vy)
        let normX = speed > 0.3 ? vx / speed : 0
        let normY = speed > 0.3 ? vy / speed : 0
        let clampTangent = { (v: Double) in min(0.45, max(-0.45, v * 0.55)) }
        switch edge {
        case .right: return atan2(clampTangent(normY), -1.0)
        case .left: return atan2(clampTangent(normY), 1.0)
        case .top: return atan2(-1.0, clampTangent(normX))
        case .bottom: return atan2(1.0, clampTangent(normX))
        }
    }

    private func outwardArrowAngle(vx: Double, vy: Double) -> Double {
        let speed = hypot(vx, vy)
        let normX = speed > 0.3 ? vx / speed : 0
        let normY = speed > 0.3 ? vy / speed : 0
        let clampTangent = { (v: Double) in min(0.40, max(-0.40, v * 0.5)) }
        switch edge {
        case .right: return atan2(clampTangent(normY), 1.0)
        case .left: return atan2(clampTangent(normY), -1.0)
        case .top: return atan2(1.0, clampTangent(normX))
        case .bottom: return atan2(-1.0, clampTangent(normX))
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
