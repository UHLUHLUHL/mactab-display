import AppKit
import ApplicationServices
import InputShareCore

/// Explicit developer check for the foreground/cursor regression. No Android connection.
/// Temporarily captures input for 100 ms, then verifies cursor and foreground restoration.
final class CaptureCheck: NSObject, NSApplicationDelegate {
    private let capture = PointerCapture()
    func applicationDidFinishLaunching(_ notification:Notification) {
        guard AXIsProcessTrusted() else { print("FAIL: accessibility permission is required"); exit(1) }
        let original = CGEvent(source:nil)!.location
        let previous = NSWorkspace.shared.frontmostApplication?.processIdentifier
        let bounds = CGDisplayBounds(CGMainDisplayID())
        let screen = MacScreen(id:CGMainDisplayID(),bounds:Rect(bounds.minX,bounds.minY,bounds.width,bounds.height),name:"Capture check")
        capture.acquire(screen:screen) { [self] success in
            DispatchQueue.main.asyncAfter(deadline:.now()+0.1) { [self] in
                let p = CGEvent(source:nil)!.location
                let expected = CGPoint(x:min(bounds.maxX-2,max(bounds.minX+2,original.x)),y:min(bounds.maxY-2,max(bounds.minY+2,original.y)))
                let fixed = hypot(p.x-expected.x,p.y-expected.y) < 1
                let active = NSApp.isActive && capture.engaged
                capture.release(at:Point(original.x,original.y))
                let restored = CGEvent(source:nil)!.location
                let positionRestored = hypot(restored.x-original.x,restored.y-original.y) < 1
                let deadline = ProcessInfo.processInfo.systemUptime+0.5
                func finish() {
                    let foregroundRestored = previous == nil || NSWorkspace.shared.frontmostApplication?.processIdentifier == previous
                    if !foregroundRestored && ProcessInfo.processInfo.systemUptime < deadline {
                        DispatchQueue.main.asyncAfter(deadline:.now()+0.01,execute:finish); return
                    }
                    print("Capture check: acquired=\(success) foreground=\(active) parked=\(fixed) p=\(p) expected=\(expected) positionRestored=\(positionRestored) foregroundRestored=\(foregroundRestored)")
                    exit(success && active && fixed && positionRestored && foregroundRestored ? 0 : 1)
                }
                finish()
            }
        }
    }
}

/// A short, non-interactive visual check; never captures input or connects Android.
/// Bottom edge of the main display: approach -> push -> send, receive, then approach and leave.
final class TransitionPreview: NSObject, NSApplicationDelegate {
    private let transition = EdgeTransition()
    private var timer: Timer?
    func applicationDidFinishLaunching(_ notification:Notification) {
        let r = CGDisplayBounds(CGMainDisplayID())
        let screen = MacScreen(id:CGMainDisplayID(),bounds:Rect(r.minX,r.minY,r.width,r.height),name:"Preview")
        let bottom = r.maxY - 1
        let start = CACurrentMediaTime()
        var sent = false, returned = false
        timer = Timer.scheduledTimer(withTimeInterval: 1.0 / 120, repeats: true) { [self] _ in
            let t = CACurrentMediaTime() - start
            func ease(_ a: Double, _ b: Double) -> Double { let x = max(0, min(1, (t - a) / (b - a))); return x * x * (3 - 2 * x) }
            switch t {
            case ..<0.9:   // 1. glide into the recognition zone and settle at the edge
                transition.hover(screen: screen, edge: .bottom, point: Point(r.midX, bottom - 14 + 14 * ease(0.1, 0.8)))
            case ..<1.3:   // 2. push on
                transition.sending(screen: screen, edge: .bottom, point: Point(r.midX, bottom), progress: ease(0.9, 1.25), direction: Point(0, 6))
            case ..<2.2:   // 3. crossed
                if !sent { sent = true; transition.sent() }
            case ..<4.4:   // 4. come back through the edge, rest close to it, then pull away
                let p = Point(r.midX + 160 + 60 * ease(3.0, 3.3), bottom - 20 * ease(2.3, 2.6) - 140 * ease(3.9, 4.3))
                if !returned { returned = true; transition.returned(screen: screen, edge: .bottom, point: p, direction: Point(0, -10)) }
                else { transition.updateReceive(screen: screen, point: p, direction: Point(0, -10)) }
            case ..<5.6:   // 5. touch the zone, then leave without crossing
                let y = t < 5.1 ? bottom - 12 + 10 * ease(4.4, 4.8) : bottom - 2 - 20 * ease(5.1, 5.3)
                let p = Point(r.midX - 200, y)
                if bottom - y <= EdgeTransition.zone { transition.hover(screen: screen, edge: .bottom, point: p) } else { transition.endHover() }
            default:
                exit(0)
            }
        }
    }
}
