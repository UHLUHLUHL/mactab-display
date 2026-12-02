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
final class TransitionPreview: NSObject, NSApplicationDelegate {
    private let transition = EdgeTransition()
    func applicationDidFinishLaunching(_ notification:Notification) {
        let r = CGDisplayBounds(CGMainDisplayID())
        let screen = MacScreen(id:CGMainDisplayID(),bounds:Rect(r.minX,r.minY,r.width,r.height),name:"Preview")
        let bottomCenter = Point(r.midX, r.maxY - 1)

        // 1. Fast commit on the bottom edge (sending immediately followed by sent)
        transition.sending(screen: screen, edge: .bottom, point: bottomCenter, progress: 1.0, direction: Point(2, 16))
        transition.sent()

        // 2. Slow diagonal push followed by sent
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.35) { [self] in
            transition.sending(screen: screen, edge: .bottom, point: Point(r.midX + 30, r.maxY - 1), progress: 0.35, direction: Point(8, 10))
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.42) { [self] in
            transition.sending(screen: screen, edge: .bottom, point: Point(r.midX + 38, r.maxY - 1), progress: 0.72, direction: Point(8, 10))
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.50) { [self] in
            transition.sending(screen: screen, edge: .bottom, point: Point(r.midX + 46, r.maxY - 1), progress: 1.0, direction: Point(8, 10))
            transition.sent()
        }

        // 3. Receive emerge on the bottom edge for side-by-side comparison
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.85) { [self] in
            transition.returned(screen: screen, edge: .bottom, point: bottomCenter, direction: Point(-4, -14))
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.90) { [self] in
            transition.updateReceive(screen: screen, point: Point(r.midX - 10, r.maxY - 48), direction: Point(-4, -14))
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.08) { [self] in
            transition.updateReceive(screen: screen, point: Point(r.midX - 24, r.maxY - 150), direction: Point(-4, -14))
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.45) { exit(0) }
    }
}
