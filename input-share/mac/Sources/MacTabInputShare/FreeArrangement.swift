import Foundation
import CoreGraphics
import InputShareCore

struct EdgeBridge: Equatable {
    let macScreenID: UInt32
    let macEdge: Edge
    let macMin: Double
    let macMax: Double
    let winMonitor: RemoteMonitor
    let winEdge: Edge
    let winMin: Double
    let winMax: Double

    func toPayload() -> [String: Any] {
        [
            "macScreenId": macScreenID,
            "monitorId": winMonitor.id,
            "winEdge": winEdge.rawValue,
            "winMin": winMin,
            "winMax": winMax,
            "macEdge": macEdge.rawValue,
            "macMin": macMin,
            "macMax": macMax,
        ]
    }
}

struct ArrangeNode: Equatable {
    let id: String
    let isMac: Bool
    var title: String
    var subtitle: String
    var rect: Rect
    let nativeRect: Rect
    let macDisplayID: UInt32?
    let winMonitor: RemoteMonitor?
}

struct SnapGuide: Equatable {
    let isVertical: Bool
    let coord: Double
    let start: Double
    let end: Double
}

struct FreeArrangement {
    var nodes: [ArrangeNode] = []
    var guides: [SnapGuide] = []

    /// Initial positions for this desk. Native coordinates remain independent of
    /// canvas millimetres; shared-edge fractions map between both accurately.
    static func desktop(macScreens: [MacScreen], winMonitors: [RemoteMonitor], profile: DesktopProfile) -> FreeArrangement {
        var result = FreeArrangement()
        let builtin = macScreens.first { $0.isBuiltIn }
        let external = macScreens.first { !$0.isBuiltIn }
        let anchor = profile == .external ? (external ?? builtin) : (builtin ?? external)
        guard let anchor else { return result }
        func macSize(_ screen: MacScreen) -> Point {
            Point(screen.widthMM > 0 ? screen.widthMM * 2 : screen.bounds.width * 0.65,
                  screen.heightMM > 0 ? screen.heightMM * 2 : screen.bounds.height * 0.65)
        }
        func winSize(_ monitor: RemoteMonitor) -> Point {
            Point(monitor.widthMM > 0 ? monitor.widthMM * 2 : monitor.width * 0.65,
                  monitor.heightMM > 0 ? monitor.heightMM * 2 : monitor.height * 0.65)
        }
        let size = macSize(anchor)
        for screen in macScreens {
            let s = macSize(screen)
            let origin: Point = screen.id == anchor.id ? Point(0, 0) : Point((size.x-s.x)/2, size.y)
            result.nodes.append(ArrangeNode(id: "mac:\(screen.id)", isMac: true, title: screen.name,
                subtitle: screen.isBuiltIn ? "맥북" : "Mac 외부 화면",
                rect: Rect(origin.x, origin.y, s.x, s.y), nativeRect: screen.bounds, macDisplayID: screen.id, winMonitor: nil))
        }
        guard let shared = winMonitors.first(where: { $0.model.localizedCaseInsensitiveContains("AW2525HM") })
                ?? winMonitors.first(where: \.isPrimary) ?? winMonitors.first else { return result }
        let ws = winSize(shared)
        let sharedOrigin = profile == .external ? Point(-ws.x, (size.y-ws.y)/2) : Point((size.x-ws.x)/2, -ws.y)
        var left = sharedOrigin.x
        let ordered = [shared] + winMonitors.filter { $0.id != shared.id }.sorted { $0.x > $1.x }
        for monitor in ordered {
            let s = winSize(monitor)
            let p: Point
            if monitor.id == shared.id { p = sharedOrigin }
            else { left -= s.x; p = Point(left, sharedOrigin.y+(ws.y-s.y)/2) }
            result.nodes.append(ArrangeNode(id: "win:\(monitor.id)", isMac: false, title: monitor.name,
                subtitle: monitor.isPrimary ? "Windows 주화면" : "Windows",
                rect: Rect(p.x,p.y,s.x,s.y), nativeRect: Rect(monitor.x,monitor.y,monitor.width,monitor.height),
                macDisplayID: nil, winMonitor: monitor))
        }
        return result
    }

    /// Builds arrangeable nodes from Mac screens and Windows monitors using saved origins (or sensible defaults).
    static func build(
        macScreens: [MacScreen],
        primaryMacID: UInt32,
        winMonitors: [RemoteMonitor],
        savedOrigins: [String: Point],
        defaultLayout: Layout
    ) -> FreeArrangement {
        var nodes: [ArrangeNode] = []
        guard let anchorMac = macScreens.first(where: { $0.id == primaryMacID }) ?? macScreens.first else {
            return FreeArrangement()
        }

        // Convert Mac screens (placed at their CGDisplayBounds or saved origins)
        for s in macScreens {
            let id = "mac:\(s.id)"
            let origin = savedOrigins[id]
                ?? (s.id == primaryMacID ? savedOrigins["mac:primary"] : nil)
                ?? Point(s.bounds.x, s.bounds.y)
            nodes.append(ArrangeNode(
                id: id,
                isMac: true,
                title: s.name,
                subtitle: s.id == primaryMacID ? "Mac 기준 화면" : "Mac 화면",
                rect: Rect(origin.x, origin.y, s.bounds.width, s.bounds.height),
                nativeRect: s.bounds,
                macDisplayID: s.id,
                winMonitor: nil
            ))
        }

        // Scale Windows physical monitors into logical canvas size proportional to their DPI so tiles feel natural next to Mac.
        let winLogicalOrigin: Point = {
            let base = nodes.first(where: { $0.macDisplayID == anchorMac.id })?.rect ?? anchorMac.bounds
            switch defaultLayout.edge {
            case .left: return Point(base.x - 1600, base.y)
            case .right: return Point(base.maxX, base.y)
            case .top: return Point(base.x, base.y - 1000)
            case .bottom: return Point(base.x, base.maxY)
            }
        }()

        // Compute normalized logical sizes for Windows monitors preserving their relative Windows desktop arrangement
        var winScaleFactors: [String: Double] = [:]
        for m in winMonitors {
            let dpiFactor = max(1.0, m.dpi / 96.0)
            // Keep physical monitors close to Mac logical point scale (~1440..1920 wide)
            winScaleFactors[m.id] = 0.72 / dpiFactor * (m.dpi / 96.0)
        }
        let canvasRatio = 0.65
        let minWinX = winMonitors.map(\.x).min() ?? 0
        let minWinY = winMonitors.map(\.y).min() ?? 0

        for m in winMonitors {
            let id = "win:\(m.id)"
            let w = max(240, m.width * canvasRatio)
            let h = max(160, m.height * canvasRatio)
            let defaultOrigin = Point(
                winLogicalOrigin.x + (m.x - minWinX) * canvasRatio,
                winLogicalOrigin.y + (m.y - minWinY) * canvasRatio
            )
            let origin = savedOrigins[id] ?? defaultOrigin
            nodes.append(ArrangeNode(
                id: id,
                isMac: false,
                title: m.name,
                subtitle: m.isPrimary ? "주 모니터 · 드래그하여 이동" : "드래그하여 이동",
                rect: Rect(origin.x, origin.y, w, h),
                nativeRect: Rect(m.x, m.y, m.width, m.height),
                macDisplayID: nil,
                winMonitor: m
            ))
        }

        var arr = FreeArrangement(nodes: nodes, guides: [])
        // If no saved origins yet for Windows monitors, snap the primary/first Windows monitor cleanly onto the Mac edge.
        if !winMonitors.isEmpty && !winMonitors.contains(where: { savedOrigins["win:\($0.id)"] != nil }) {
            arr.snapInitialWindowsGroup(anchorMacID: "mac:\(anchorMac.id)", edge: defaultLayout.edge)
        }
        return arr
    }

    private mutating func snapInitialWindowsGroup(anchorMacID: String, edge: Edge) {
        guard let macNode = nodes.first(where: { $0.id == anchorMacID }) else { return }
        let winIndices = nodes.indices.filter { !nodes[$0].isMac }
        guard !winIndices.isEmpty else { return }

        let minX = winIndices.map { nodes[$0].rect.x }.min()!
        let minY = winIndices.map { nodes[$0].rect.y }.min()!
        let maxX = winIndices.map { nodes[$0].rect.maxX }.max()!
        let maxY = winIndices.map { nodes[$0].rect.maxY }.max()!
        let gw = maxX - minX, gh = maxY - minY

        let dx: Double, dy: Double
        switch edge {
        case .left:
            dx = (macNode.rect.x - gw) - minX
            dy = (macNode.rect.center.y - gh / 2) - minY
        case .right:
            dx = macNode.rect.maxX - minX
            dy = (macNode.rect.center.y - gh / 2) - minY
        case .top:
            dx = (macNode.rect.center.x - gw / 2) - minX
            dy = (macNode.rect.y - gh) - minY
        case .bottom:
            dx = (macNode.rect.center.x - gw / 2) - minX
            dy = macNode.rect.maxY - minY
        }
        for idx in winIndices {
            nodes[idx].rect.x += dx
            nodes[idx].rect.y += dy
        }
    }

    /// Moves node at `index` toward `(proposedX, proposedY)` with magnetic edge + alignment snapping and updates visual guides.
    mutating func moveNode(at index: Int, to proposed: Point, snapDistance: Double) {
        guard nodes.indices.contains(index) else { return }
        var r = nodes[index].rect
        r.x = proposed.x
        r.y = proposed.y

        var bestDX: (dist: Double, delta: Double, guide: SnapGuide?)?
        var bestDY: (dist: Double, delta: Double, guide: SnapGuide?)?

        for (i, other) in nodes.enumerated() where i != index {
            let b = other.rect

            // Edge-to-edge magnetic contact on X (left/right touching) when vertically overlapping or close
            let yClose = min(r.maxY, b.maxY) - max(r.y, b.y) > -snapDistance
            if yClose {
                let candidatesX: [(Double, Double)] = [
                    (b.x - r.maxX, b.x),      // r.right -> b.left
                    (b.maxX - r.x, b.maxX),   // r.left -> b.right
                ]
                for (delta, gx) in candidatesX {
                    let d = abs(delta)
                    if d <= snapDistance && (bestDX == nil || d < bestDX!.dist) {
                        let g = SnapGuide(isVertical: true, coord: gx, start: min(r.y, b.y), end: max(r.maxY, b.maxY))
                        bestDX = (d, delta, g)
                    }
                }
            }

            // Edge-to-edge magnetic contact on Y (top/bottom touching) when horizontally overlapping or close
            let xClose = min(r.maxX, b.maxX) - max(r.x, b.x) > -snapDistance
            if xClose {
                let candidatesY: [(Double, Double)] = [
                    (b.y - r.maxY, b.y),      // r.bottom -> b.top
                    (b.maxY - r.y, b.maxY),   // r.top -> b.bottom
                ]
                for (delta, gy) in candidatesY {
                    let d = abs(delta)
                    if d <= snapDistance && (bestDY == nil || d < bestDY!.dist) {
                        let g = SnapGuide(isVertical: false, coord: gy, start: min(r.x, b.x), end: max(r.maxX, b.maxX))
                        bestDY = (d, delta, g)
                    }
                }
            }

            // Alignment snaps (edges & centers)
            let alignDist = snapDistance * 0.65
            let alignX: [(Double, Double)] = [
                (b.x - r.x, b.x),
                (b.maxX - r.maxX, b.maxX),
                (b.center.x - r.center.x, b.center.x),
            ]
            for (delta, gx) in alignX {
                let d = abs(delta)
                if d <= alignDist && (bestDX == nil || d < bestDX!.dist) {
                    let g = SnapGuide(isVertical: true, coord: gx, start: min(r.y, b.y), end: max(r.maxY, b.maxY))
                    bestDX = (d, delta, g)
                }
            }

            let alignY: [(Double, Double)] = [
                (b.y - r.y, b.y),
                (b.maxY - r.maxY, b.maxY),
                (b.center.y - r.center.y, b.center.y),
            ]
            for (delta, gy) in alignY {
                let d = abs(delta)
                if d <= alignDist && (bestDY == nil || d < bestDY!.dist) {
                    let g = SnapGuide(isVertical: false, coord: gy, start: min(r.x, b.x), end: max(r.maxX, b.maxX))
                    bestDY = (d, delta, g)
                }
            }
        }

        guides.removeAll()
        if let sx = bestDX {
            r.x += sx.delta
            if let g = sx.guide { guides.append(g) }
        }
        if let sy = bestDY {
            r.y += sy.delta
            if let g = sy.guide { guides.append(g) }
        }
        nodes[index].rect = r
    }

    /// Ensures node at `index` does not overlap any other node by pushing it to the nearest touching edge.
    mutating func resolveOverlap(at index: Int) {
        guides.removeAll()
        guard nodes.indices.contains(index) else { return }
        var r = nodes[index].rect

        for _ in 0..<4 {
            var moved = false
            for (i, other) in nodes.enumerated() where i != index {
                let b = other.rect
                let ox = min(r.maxX, b.maxX) - max(r.x, b.x)
                let oy = min(r.maxY, b.maxY) - max(r.y, b.y)
                if ox > 2 && oy > 2 {
                    // Push out along minimum penetration axis
                    let pushLeft = r.maxX - b.x
                    let pushRight = b.maxX - r.x
                    let pushUp = r.maxY - b.y
                    let pushDown = b.maxY - r.y
                    let m = min(min(pushLeft, pushRight), min(pushUp, pushDown))
                    if m == pushLeft { r.x = b.x - r.width }
                    else if m == pushRight { r.x = b.maxX }
                    else if m == pushUp { r.y = b.y - r.height }
                    else { r.y = b.maxY }
                    moved = true
                }
            }
            if !moved { break }
        }
        nodes[index].rect = r
    }

    /// Computes all active crossing bridges between Mac screens and Windows monitors.
    func bridges(gapTolerance: Double = 14.0) -> [EdgeBridge] {
        var result: [EdgeBridge] = []
        let macNodes = nodes.filter { $0.isMac && $0.macDisplayID != nil }
        let winNodes = nodes.filter { !$0.isMac && $0.winMonitor != nil }

        for mNode in macNodes {
            guard let macID = mNode.macDisplayID else { continue }
            let m = mNode.rect
            for wNode in winNodes {
                guard let winMon = wNode.winMonitor else { continue }
                let w = wNode.rect

                // 1. Mac.right <-> Win.left
                if abs(m.maxX - w.x) <= gapTolerance {
                    let s = max(m.y, w.y), e = min(m.maxY, w.maxY)
                    if e - s >= 12 {
                        result.append(EdgeBridge(
                            macScreenID: macID, macEdge: .right,
                            macMin: clamp01((s - m.y) / m.height), macMax: clamp01((e - m.y) / m.height),
                            winMonitor: winMon, winEdge: .left,
                            winMin: clamp01((s - w.y) / w.height), winMax: clamp01((e - w.y) / w.height)
                        ))
                    }
                }
                // 2. Mac.left <-> Win.right
                if abs(m.x - w.maxX) <= gapTolerance {
                    let s = max(m.y, w.y), e = min(m.maxY, w.maxY)
                    if e - s >= 12 {
                        result.append(EdgeBridge(
                            macScreenID: macID, macEdge: .left,
                            macMin: clamp01((s - m.y) / m.height), macMax: clamp01((e - m.y) / m.height),
                            winMonitor: winMon, winEdge: .right,
                            winMin: clamp01((s - w.y) / w.height), winMax: clamp01((e - w.y) / w.height)
                        ))
                    }
                }
                // 3. Mac.bottom <-> Win.top
                if abs(m.maxY - w.y) <= gapTolerance {
                    let s = max(m.x, w.x), e = min(m.maxX, w.maxX)
                    if e - s >= 12 {
                        result.append(EdgeBridge(
                            macScreenID: macID, macEdge: .bottom,
                            macMin: clamp01((s - m.x) / m.width), macMax: clamp01((e - m.x) / m.width),
                            winMonitor: winMon, winEdge: .top,
                            winMin: clamp01((s - w.x) / w.width), winMax: clamp01((e - w.x) / w.width)
                        ))
                    }
                }
                // 4. Mac.top <-> Win.bottom
                if abs(m.y - w.maxY) <= gapTolerance {
                    let s = max(m.x, w.x), e = min(m.maxX, w.maxX)
                    if e - s >= 12 {
                        result.append(EdgeBridge(
                            macScreenID: macID, macEdge: .top,
                            macMin: clamp01((s - m.x) / m.width), macMax: clamp01((e - m.x) / m.width),
                            winMonitor: winMon, winEdge: .bottom,
                            winMin: clamp01((s - w.x) / w.width), winMax: clamp01((e - w.x) / w.width)
                        ))
                    }
                }
            }
        }
        return result
    }

    /// Checks if a Mac pointer `p` at `macScreen` boundary can cross into a Windows monitor via a bridge.
    func crossing(at p: Point, macScreen: MacScreen, margin: Double = 3.0) -> (bridge: EdgeBridge, winPoint: Point)? {
        let b = macScreen.bounds
        let allBridges = bridges()
        for br in allBridges where br.macScreenID == macScreen.id {
            let atEdge: Bool
            let macFrac: Double
            switch br.macEdge {
            case .left:
                atEdge = abs(p.x - b.x) <= margin
                macFrac = (p.y - b.y) / max(1.0, b.height)
            case .right:
                atEdge = abs(p.x - b.maxX) <= margin
                macFrac = (p.y - b.y) / max(1.0, b.height)
            case .top:
                atEdge = abs(p.y - b.y) <= margin
                macFrac = (p.x - b.x) / max(1.0, b.width)
            case .bottom:
                atEdge = abs(p.y - b.maxY) <= margin
                macFrac = (p.x - b.x) / max(1.0, b.width)
            }
            guard atEdge, macFrac >= br.macMin - 0.015, macFrac <= br.macMax + 0.015 else { continue }
            let span = br.macMax - br.macMin
            let t = span > 0.001 ? clamp01((macFrac - br.macMin) / span) : 0.5
            let winFrac = clamp01(br.winMin + t * (br.winMax - br.winMin))

            let m = br.winMonitor
            let winPt: Point
            switch br.winEdge {
            case .left: winPt = Point(m.x + 3, m.y + clamp(winFrac * m.height, 3, m.height - 4))
            case .right: winPt = Point(m.x + m.width - 4, m.y + clamp(winFrac * m.height, 3, m.height - 4))
            case .top: winPt = Point(m.x + clamp(winFrac * m.width, 3, m.width - 4), m.y + 3)
            case .bottom: winPt = Point(m.x + clamp(winFrac * m.width, 3, m.width - 4), m.y + m.height - 4)
            }
            return (br, winPt)
        }
        return nil
    }

    private func clamp01(_ v: Double) -> Double { min(1.0, max(0.0, v)) }
    private func clamp(_ v: Double, _ lo: Double, _ hi: Double) -> Double { min(hi, max(lo, v)) }
}
