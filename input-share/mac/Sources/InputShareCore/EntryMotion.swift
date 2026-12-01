import Foundation

/// Only carry recent physical movement across the entry acknowledgement.
/// A delayed acknowledgement must not replay an entire gesture as one HID report.
public struct EntryMotionBudget {
    private var remaining = 12.0
    public init() {}

    public mutating func take(_ delta: Point, sampleTime: UInt64, acknowledgement: UInt64) -> Point? {
        guard sampleTime <= acknowledgement, acknowledgement - sampleTime <= 16_000_000 else { return nil }
        let length = hypot(delta.x, delta.y)
        guard length.isFinite, length > 0, remaining > 0 else { return nil }
        let distance = min(length, remaining)
        remaining -= distance
        return Point(delta.x * distance / length, delta.y * distance / length)
    }
}
