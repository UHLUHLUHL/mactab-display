import Foundation

/// Rendered parameters for a single frame of the Mac edge send ("Bezel Portal Slit") animation.
public struct EdgeSendFrame: Equatable {
    public var along: Double
    public var halfSpan: Double
    public var depth: Double
    public var skew: Double
    public var coreAlpha: Double
    public var rimAlpha: Double
    public var chevronOffset: Double
    public var chevronAlpha: Double
    public var tailBulge: Double
    public var tailAlpha: Double
    public var finished: Bool

    public static let zero = EdgeSendFrame(
        along: 0,
        halfSpan: 0,
        depth: 0,
        skew: 0,
        coreAlpha: 0,
        rimAlpha: 0,
        chevronOffset: 10,
        chevronAlpha: 0,
        tailBulge: 0,
        tailAlpha: 0,
        finished: false
    )

    public init(
        along: Double,
        halfSpan: Double,
        depth: Double,
        skew: Double,
        coreAlpha: Double,
        rimAlpha: Double,
        chevronOffset: Double = 10,
        chevronAlpha: Double = 0,
        tailBulge: Double = 0,
        tailAlpha: Double = 0,
        finished: Bool = false
    ) {
        self.along = along
        self.halfSpan = halfSpan
        self.depth = depth
        self.skew = skew
        self.coreAlpha = coreAlpha
        self.rimAlpha = rimAlpha
        self.chevronOffset = chevronOffset
        self.chevronAlpha = chevronAlpha
        self.tailBulge = tailBulge
        self.tailAlpha = tailAlpha
        self.finished = finished
    }
}

/// Pure state machine driving the sender-side "Bezel Portal Slit & Outward Slipstream" wave.
/// Opens a thin luminous slit along the bezel on push, flashes an outward chevron on commit,
/// and zip-closes from both ends toward the exit point without pushing inward against the cursor.
public struct EdgeSendState {
    public enum Phase: Equatable {
        case idle
        case sending
        case releasing
        case cancelling
    }

    public private(set) var phase: Phase = .idle
    public private(set) var current: EdgeSendFrame = .zero
    public private(set) var isSettledInSending = false

    private var hasReceiveTail = false
    private var receiveTailAlong = 0.0
    private var receiveTailBulge = 0.0
    private var receiveTailAlpha = 0.0

    private var tailStartBulge = 0.0
    private var tailStartAlpha = 0.0
    private var tailElapsed = 0.0
    private let tailCollapseDuration = 0.045

    private var targetAlong = 0.0
    private var targetTilt = 0.0
    private var currentTilt = 0.0
    private var targetProgress = 0.0

    private var startFrame: EdgeSendFrame = .zero
    private var releaseTilt = 0.0
    private var elapsed = 0.0
    private var crestHalfSpan = 78.0
    private let phaseADuration = 0.036
    private let retractDuration = 0.174

    public init() {}

    public mutating func reset() {
        phase = .idle
        current = .zero
        isSettledInSending = false
        hasReceiveTail = false
        receiveTailAlong = 0
        receiveTailBulge = 0
        receiveTailAlpha = 0
        tailStartBulge = 0
        tailStartAlpha = 0
        tailElapsed = 0
        targetAlong = 0
        targetTilt = 0
        currentTilt = 0
        targetProgress = 0
        startFrame = .zero
        releaseTilt = 0
        elapsed = 0
        crestHalfSpan = 78.0
    }

    /// Captures the visible tail of a receive-emerge wave so an immediate re-entry
    /// collapses the leftover bulge smoothly over 45ms while opening the exit slit.
    public mutating func seedFromReceive(
        along: Double,
        halfSpan _: Double,
        bulge: Double,
        skew _: Double,
        bodyAlpha: Double
    ) {
        guard bulge > 0.2, bodyAlpha > 0.01 else { return }
        hasReceiveTail = true
        receiveTailAlong = along
        receiveTailBulge = bulge
        receiveTailAlpha = bodyAlpha
    }

    /// Starts or updates the bezel portal slit and returns the immediate frame to render.
    @discardableResult
    public mutating func beginOrUpdateSending(
        pos: Double,
        progress: Double,
        tilt nextTilt: Double,
        directionMagnitude: Double
    ) -> EdgeSendFrame {
        let p = min(1.0, max(0.0, progress))
        let eased = Self.easeOutCubic(p)
        targetAlong = pos
        targetProgress = p
        isSettledInSending = false

        if phase == .idle {
            currentTilt = nextTilt
            targetTilt = nextTilt
            if hasReceiveTail {
                // Consume one-shot receive tail immediately so subsequent sending updates do not re-enter.
                hasReceiveTail = false
                tailStartBulge = receiveTailBulge
                tailStartAlpha = receiveTailAlpha
                tailElapsed = 0
                let initDepth = 6.5 + 8.5 * eased
                current = EdgeSendFrame(
                    along: pos,
                    halfSpan: 38.0 + 40.0 * eased,
                    depth: initDepth,
                    skew: nextTilt * 9.0 * (initDepth / 15.0),
                    coreAlpha: 0.60 + 0.32 * eased,
                    rimAlpha: 0.65 + 0.30 * eased,
                    chevronOffset: 11.5 - 3.0 * eased,
                    chevronAlpha: 0.30 + 0.55 * eased,
                    tailBulge: tailStartBulge,
                    tailAlpha: tailStartAlpha,
                    finished: false
                )
            } else {
                tailStartBulge = 0
                tailStartAlpha = 0
                tailElapsed = 0
                let initDepth = 6.0 + 9.0 * eased
                current = EdgeSendFrame(
                    along: pos,
                    halfSpan: 34.0 + 44.0 * eased,
                    depth: initDepth,
                    skew: nextTilt * 9.0 * (initDepth / 15.0),
                    coreAlpha: 0.55 + 0.37 * eased,
                    rimAlpha: 0.62 + 0.33 * eased,
                    chevronOffset: 11.5 - 3.0 * eased,
                    chevronAlpha: 0.28 + 0.57 * eased,
                    tailBulge: 0,
                    tailAlpha: 0,
                    finished: false
                )
            }
            phase = .sending
            return current
        }

        if phase == .releasing || phase == .cancelling {
            hasReceiveTail = false
            currentTilt = nextTilt
            targetTilt = nextTilt
            current.halfSpan = max(current.halfSpan, 36.0 + 42.0 * eased)
            current.depth = max(current.depth, 6.2 + 8.8 * eased)
            current.coreAlpha = max(current.coreAlpha, 0.58 + 0.34 * eased)
            current.rimAlpha = max(current.rimAlpha, 0.64 + 0.31 * eased)
            current.chevronOffset = 11.5 - 3.0 * eased
            current.chevronAlpha = max(current.chevronAlpha, 0.30 + 0.55 * eased)
            current.finished = false
            phase = .sending
            return current
        }

        // Already in .sending
        if directionMagnitude > 0.35 {
            targetTilt = targetTilt * 0.55 + nextTilt * 0.45
        }
        return current
    }

    /// Transitions into Flash & Pull (0..36ms) followed by Zip-Close retraction (36..210ms).
    public mutating func finishSending() {
        if phase == .idle && hasReceiveTail {
            _ = beginOrUpdateSending(pos: receiveTailAlong, progress: 1.0, tilt: targetTilt, directionMagnitude: 0)
        }
        guard phase == .sending || phase == .cancelling else { return }

        startFrame = current
        releaseTilt = abs(targetTilt) >= abs(currentTilt) ? targetTilt : currentTilt
        crestHalfSpan = max(startFrame.halfSpan, 78.0)
        elapsed = 0
        isSettledInSending = false
        phase = .releasing
    }

    /// Cancels an active or releasing slit smoothly over 100ms.
    @discardableResult
    public mutating func cancelSending() -> EdgeSendFrame {
        guard phase == .sending || phase == .releasing else {
            return current
        }
        hasReceiveTail = false
        isSettledInSending = false
        if current.depth < 0.2 && current.coreAlpha < 0.02 && current.tailAlpha < 0.02 {
            reset()
            return EdgeSendFrame(along: 0, halfSpan: 0, depth: 0, skew: 0, coreAlpha: 0, rimAlpha: 0, finished: true)
        }
        startFrame = current
        elapsed = 0
        phase = .cancelling
        return current
    }

    /// Advances the active phase by `rawDt` seconds and returns the resulting frame.
    @discardableResult
    public mutating func step(dt rawDt: Double) -> EdgeSendFrame {
        switch phase {
        case .idle:
            return current

        case .sending:
            let dt = min(0.05, max(0.001, rawDt))
            let alpha = 1.0 - exp(-24.0 * dt)
            let tiltAlpha = 1.0 - exp(-14.0 * dt)
            let eased = Self.easeOutCubic(targetProgress)
            let goalHalfSpan = 34.0 + 44.0 * eased
            let goalDepth = 6.0 + 9.0 * eased
            let goalCore = 0.55 + 0.37 * eased
            let goalRim = 0.62 + 0.33 * eased
            let goalChevOffset = 11.5 - 3.0 * eased
            let goalChevAlpha = 0.28 + 0.57 * eased

            currentTilt += (targetTilt - currentTilt) * tiltAlpha
            let goalSkew = currentTilt * 9.0 * (goalDepth / 15.0)

            current.along += (targetAlong - current.along) * alpha
            current.halfSpan += (goalHalfSpan - current.halfSpan) * alpha
            current.depth += (goalDepth - current.depth) * alpha
            current.coreAlpha += (goalCore - current.coreAlpha) * alpha
            current.rimAlpha += (goalRim - current.rimAlpha) * alpha
            current.skew += (goalSkew - current.skew) * alpha
            current.chevronOffset += (goalChevOffset - current.chevronOffset) * alpha
            current.chevronAlpha += (goalChevAlpha - current.chevronAlpha) * alpha
            advanceTailCollapse(dt: min(0.020, dt))
            current.finished = false

            let settled = abs(targetAlong - current.along) < 0.02
                && abs(targetTilt - currentTilt) < 0.002
                && abs(goalDepth - current.depth) < 0.03
                && abs(goalHalfSpan - current.halfSpan) < 0.05
                && abs(goalCore - current.coreAlpha) < 0.003
                && abs(goalChevOffset - current.chevronOffset) < 0.05
                && current.tailAlpha <= 0.002

            if settled {
                currentTilt = targetTilt
                current.along = targetAlong
                current.halfSpan = goalHalfSpan
                current.depth = goalDepth
                current.coreAlpha = goalCore
                current.rimAlpha = goalRim
                current.skew = currentTilt * 9.0 * (goalDepth / 15.0)
                current.chevronOffset = goalChevOffset
                current.chevronAlpha = goalChevAlpha
                current.tailBulge = 0
                current.tailAlpha = 0
                isSettledInSending = true
            } else {
                isSettledInSending = false
            }
            return current

        case .releasing:
            // Clamp dt to 20ms so app-activation hitches never skip the outward flash/pull phase.
            let dt = min(0.020, max(0.001, rawDt))
            elapsed += dt
            advanceTailCollapse(dt: dt)

            let crestAlong = targetAlong + releaseTilt * 4.0
            let crestSkew = releaseTilt * 9.0

            if elapsed <= phaseADuration {
                let s = min(1.0, elapsed / phaseADuration)
                let eA = Self.easeOutQuad(s)
                current = EdgeSendFrame(
                    along: Self.lerp(startFrame.along, crestAlong, eA),
                    halfSpan: Self.lerp(startFrame.halfSpan, crestHalfSpan, eA),
                    depth: Self.lerp(startFrame.depth, 18.0, eA),
                    skew: Self.lerp(startFrame.skew, crestSkew, eA),
                    coreAlpha: Self.lerp(startFrame.coreAlpha, 0.98, eA),
                    rimAlpha: Self.lerp(startFrame.rimAlpha, 1.0, eA),
                    chevronOffset: Self.lerp(max(8.5, startFrame.chevronOffset), 6.0, eA),
                    chevronAlpha: Self.lerp(max(0.45, startFrame.chevronAlpha), 0.98, eA),
                    tailBulge: current.tailBulge,
                    tailAlpha: current.tailAlpha,
                    finished: false
                )
                return current
            }

            let u = min(1.0, (elapsed - phaseADuration) / retractDuration)
            let zip = Self.easeInOutQuart(u)
            let depthEase = Self.easeOutCubic(u)
            let coreFadeT = min(1.0, max(0.0, (u - 0.12) / 0.88))
            let chevU = min(1.0, u / 0.58)

            let frame = EdgeSendFrame(
                along: Self.lerp(crestAlong, targetAlong + releaseTilt * 12.0, depthEase),
                halfSpan: Self.lerp(crestHalfSpan, 8.0, zip),
                depth: 18.0 * (1.0 - depthEase),
                skew: crestSkew * (1.0 - zip * 0.7),
                coreAlpha: 0.98 * (1.0 - Self.smoothstep(coreFadeT)),
                rimAlpha: 1.0 * pow(1.0 - u, 1.45),
                chevronOffset: Self.lerp(6.0, -5.5, Self.easeOutCubic(chevU)),
                chevronAlpha: 0.98 * (1.0 - Self.smoothstep(chevU)),
                tailBulge: current.tailBulge,
                tailAlpha: current.tailAlpha,
                finished: u >= 1.0
            )
            if frame.finished {
                reset()
                return EdgeSendFrame(
                    along: frame.along,
                    halfSpan: 8.0,
                    depth: 0,
                    skew: 0,
                    coreAlpha: 0,
                    rimAlpha: 0,
                    chevronOffset: -5.5,
                    chevronAlpha: 0,
                    tailBulge: 0,
                    tailAlpha: 0,
                    finished: true
                )
            }
            current = frame
            return frame

        case .cancelling:
            let dt = min(0.030, max(0.001, rawDt))
            elapsed += dt
            advanceTailCollapse(dt: dt)
            let t = min(1.0, elapsed / 0.11)
            let fade = 1.0 - Self.smoothstep(t)
            let frame = EdgeSendFrame(
                along: startFrame.along,
                halfSpan: Self.lerp(10.0, startFrame.halfSpan, fade),
                depth: startFrame.depth * fade,
                skew: startFrame.skew * fade,
                coreAlpha: startFrame.coreAlpha * fade,
                rimAlpha: startFrame.rimAlpha * fade,
                chevronOffset: startFrame.chevronOffset + 6.0 * (1.0 - fade),
                chevronAlpha: startFrame.chevronAlpha * fade,
                tailBulge: current.tailBulge,
                tailAlpha: current.tailAlpha,
                finished: t >= 1.0
            )
            if frame.finished {
                reset()
                return EdgeSendFrame(
                    along: frame.along,
                    halfSpan: 8.0,
                    depth: 0,
                    skew: 0,
                    coreAlpha: 0,
                    rimAlpha: 0,
                    chevronOffset: 10,
                    chevronAlpha: 0,
                    tailBulge: 0,
                    tailAlpha: 0,
                    finished: true
                )
            }
            current = frame
            return frame
        }
    }

    private mutating func advanceTailCollapse(dt: Double) {
        guard tailStartAlpha > 0.005 else {
            current.tailBulge = 0
            current.tailAlpha = 0
            return
        }
        tailElapsed += dt
        let t = min(1.0, tailElapsed / tailCollapseDuration)
        let remain = 1.0 - Self.easeOutCubic(t)
        current.tailBulge = tailStartBulge * remain
        current.tailAlpha = tailStartAlpha * remain
        if t >= 1.0 {
            tailStartBulge = 0
            tailStartAlpha = 0
            current.tailBulge = 0
            current.tailAlpha = 0
        }
    }

    private static func lerp(_ a: Double, _ b: Double, _ t: Double) -> Double {
        a + (b - a) * t
    }

    private static func easeOutQuad(_ t: Double) -> Double {
        1.0 - (1.0 - t) * (1.0 - t)
    }

    private static func easeOutCubic(_ t: Double) -> Double {
        1.0 - pow(1.0 - t, 3.0)
    }

    private static func easeInOutQuart(_ t: Double) -> Double {
        t < 0.5 ? 8.0 * t * t * t * t : 1.0 - pow(-2.0 * t + 2.0, 4.0) / 2.0
    }

    private static func smoothstep(_ t: Double) -> Double {
        let x = min(1.0, max(0.0, t))
        return x * x * (3.0 - 2.0 * x)
    }
}
