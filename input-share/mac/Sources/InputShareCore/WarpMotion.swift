import Foundation

/// Quartz may add a programmatic cursor warp to the next physical motion report.
/// Remove our known displacement before queuing motion or deciding an edge crossing.
public struct WarpMotion {
    public private(set) var pending = Point(0,0)
    public init() {}
    public mutating func record(from: Point, to: Point) {
        pending.x += to.x-from.x; pending.y += to.y-from.y
    }
    public mutating func filter(_ delta: Point) -> Point {
        let length2 = pending.x*pending.x + pending.y*pending.y
        guard length2 > 16 else { pending = Point(0,0); return delta }
        // Normal small reports may arrive before the warp report, even after the
        // Android entry ACK. Keep the correction until its large component arrives.
        let projection = (delta.x*pending.x + delta.y*pending.y)/length2
        guard projection > 0.45 else { return delta }
        let corrected = Point(delta.x-pending.x,delta.y-pending.y)
        pending = Point(0,0)
        return corrected
    }
}
