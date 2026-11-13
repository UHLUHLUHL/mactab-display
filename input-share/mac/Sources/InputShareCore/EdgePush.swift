import Foundation

/// A single collision is not a handoff. Continued outward movement opens the edge.
public struct EdgePush {
    public private(set) var progress = 0.0
    public private(set) var lastContact = 0.0
    private var began: Double?
    private var distance = 0.0
    public init() {}
    public mutating func reset() { began = nil; distance = 0; progress = 0; lastContact = 0 }
    @discardableResult public mutating func push(outward: Double, now: Double) -> Bool {
        guard outward > 0, outward.isFinite else { reset(); return false }
        if began == nil || now - lastContact > 0.15 {
            began = now; distance = 0; progress = 0
        } else {
            distance += min(outward, 12)
            progress = min(1, distance / 24)
        }
        lastContact = now
        return progress >= 1 && now - (began ?? now) >= 0.035
    }

    /// Dual-monitor style boundary crossing: crosses immediately on deliberate outward push
    /// (>= 4.5pt) while still accumulating slow sub-pixel nudges and tolerating sideways slides.
    @discardableResult public mutating func pushSmooth(outward: Double, atBoundary: Bool, now: Double) -> Bool {
        let threshold = 4.5
        guard atBoundary, outward.isFinite else { reset(); return false }
        if began == nil || now - lastContact > 0.65 {
            guard outward > 0 else { reset(); return false }
            began = now
            distance = min(outward, 8)
            progress = min(1, distance / threshold)
            lastContact = now
            return progress >= 1
        }
        if outward < -0.6 {
            distance = max(0, distance + outward * 1.4)
            progress = min(1, distance / threshold)
            if distance <= 0.05 { reset(); return false }
            lastContact = now
            return false
        }
        if outward > 0 {
            distance += min(outward, 10)
            progress = min(1, distance / threshold)
        }
        lastContact = now
        return progress >= 1
    }
}
