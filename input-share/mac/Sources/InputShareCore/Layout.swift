import Foundation

public struct Point: Codable, Equatable {
    public var x: Double
    public var y: Double
    public init(_ x: Double, _ y: Double) { self.x = x; self.y = y }
}

public struct Rect: Codable, Equatable {
    public var x: Double, y: Double, width: Double, height: Double
    public init(_ x: Double, _ y: Double, _ width: Double, _ height: Double) {
        self.x = x; self.y = y; self.width = width; self.height = height
    }
    public var maxX: Double { x + width }
    public var maxY: Double { y + height }
    public var center: Point { Point(x + width / 2, y + height / 2) }
}

public enum Edge: String, Codable, CaseIterable {
    case left, right, top, bottom
    public var korean: String {
        switch self { case .left: return "왼쪽"; case .right: return "오른쪽"; case .top: return "위쪽"; case .bottom: return "아래쪽" }
    }
}

/// All desktop rectangles use CoreGraphics global coordinates (positive Y down).
public struct Layout: Codable, Equatable {
    public var edge: Edge = .right
    /// Fraction of the Mac edge length, relative to centered alignment.
    public var offset: Double = 0
    public var scale: Double = 0.85
    public var displayID: UInt32 = 0
    public init() {}

    public func tabletRect(mac: Rect, width: Double, height: Double) -> Rect {
        let h = mac.height * min(1.5, max(0.3, scale))
        let w = h * max(0.1, width / max(1, height))
        switch edge {
        case .right: return Rect(mac.maxX, mac.center.y - h / 2 + offset * mac.height, w, h)
        case .left: return Rect(mac.x - w, mac.center.y - h / 2 + offset * mac.height, w, h)
        case .top: return Rect(mac.center.x - w / 2 + offset * mac.width, mac.y - h, w, h)
        case .bottom: return Rect(mac.center.x - w / 2 + offset * mac.width, mac.maxY, w, h)
        }
    }

    public func boundaryPoint(at p: Point, mac: Rect, width: Double, height: Double, margin: Double = 3) -> Point? {
        guard width > 6, height > 6, p.x.isFinite, p.y.isFinite else { return nil }
        let t = tabletRect(mac: mac, width: width, height: height)
        switch edge {
        case .right:
            guard abs(p.x - mac.maxX) <= margin, inSpan(p.y, mac.y, mac.maxY, t.y, t.maxY) else { return nil }
            return Point(3, clamp((p.y - t.y) / t.height * height, 3, height - 4))
        case .left:
            guard abs(p.x - mac.x) <= margin, inSpan(p.y, mac.y, mac.maxY, t.y, t.maxY) else { return nil }
            return Point(width - 4, clamp((p.y - t.y) / t.height * height, 3, height - 4))
        case .bottom:
            guard abs(p.y - mac.maxY) <= margin, inSpan(p.x, mac.x, mac.maxX, t.x, t.maxX) else { return nil }
            return Point(clamp((p.x - t.x) / t.width * width, 3, width - 4), 3)
        case .top:
            guard abs(p.y - mac.y) <= margin, inSpan(p.x, mac.x, mac.maxX, t.x, t.maxX) else { return nil }
            return Point(clamp((p.x - t.x) / t.width * width, 3, width - 4), height - 4)
        }
    }

    public func entry(at p: Point, delta: Point, mac: Rect, width: Double, height: Double) -> Point? {
        guard width > 6, height > 6, p.x.isFinite, p.y.isFinite else { return nil }
        let t = tabletRect(mac: mac, width: width, height: height)
        switch edge {
        case .right:
            guard delta.x > 0, abs(p.x - mac.maxX) <= 2, inSpan(p.y, mac.y, mac.maxY, t.y, t.maxY) else { return nil }
            return Point(3, clamp((p.y - t.y) / t.height * height, 3, height - 4))
        case .left:
            guard delta.x < 0, abs(p.x - mac.x) <= 2, inSpan(p.y, mac.y, mac.maxY, t.y, t.maxY) else { return nil }
            return Point(width - 4, clamp((p.y - t.y) / t.height * height, 3, height - 4))
        case .bottom:
            guard delta.y > 0, abs(p.y - mac.maxY) <= 2, inSpan(p.x, mac.x, mac.maxX, t.x, t.maxX) else { return nil }
            return Point(clamp((p.x - t.x) / t.width * width, 3, width - 4), 3)
        case .top:
            guard delta.y < 0, abs(p.y - mac.y) <= 2, inSpan(p.x, mac.x, mac.maxX, t.x, t.maxX) else { return nil }
            return Point(clamp((p.x - t.x) / t.width * width, 3, width - 4), height - 4)
        }
    }

    /// Uses measured Android coordinates, never a sum of transmitted mouse deltas.
    public func exit(at p: Point, delta: Point, mac: Rect, width: Double, height: Double) -> Point? {
        guard width > 6, height > 6, p.x.isFinite, p.y.isFinite else { return nil }
        let t = tabletRect(mac: mac, width: width, height: height)
        let global = Point(t.x + p.x / width * t.width, t.y + p.y / height * t.height)
        switch edge {
        case .right:
            guard p.x <= 2.5, delta.x < 0, inSpan(global.y, mac.y, mac.maxY, t.y, t.maxY) else { return nil }
            return Point(mac.maxX - 3, clamp(global.y, mac.y + 1, mac.maxY - 2))
        case .left:
            guard p.x >= width - 3.5, delta.x > 0, inSpan(global.y, mac.y, mac.maxY, t.y, t.maxY) else { return nil }
            return Point(mac.x + 3, clamp(global.y, mac.y + 1, mac.maxY - 2))
        case .bottom:
            guard p.y <= 2.5, delta.y < 0, inSpan(global.x, mac.x, mac.maxX, t.x, t.maxX) else { return nil }
            return Point(clamp(global.x, mac.x + 1, mac.maxX - 2), mac.maxY - 3)
        case .top:
            guard p.y >= height - 3.5, delta.y > 0, inSpan(global.x, mac.x, mac.maxX, t.x, t.maxX) else { return nil }
            return Point(clamp(global.x, mac.x + 1, mac.maxX - 2), mac.y + 3)
        }
    }

    private func inSpan(_ p: Double, _ a: Double, _ b: Double, _ c: Double, _ d: Double) -> Bool {
        p >= max(a, c) && p < min(b, d)
    }
    private func clamp(_ x: Double, _ lo: Double, _ hi: Double) -> Double { min(hi, max(lo, x)) }
}
