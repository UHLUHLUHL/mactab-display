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
        let p = Point(r.maxX,r.midY)
        transition.returned(screen:screen,edge:.right,point:p,direction:Point(-18,-10))
        DispatchQueue.main.asyncAfter(deadline:.now()+0.05) { [self] in transition.updateReceive(screen:screen,point:Point(r.maxX-48,r.midY-18),direction:Point(-18,-10)) }
        DispatchQueue.main.asyncAfter(deadline:.now()+0.22) { [self] in transition.updateReceive(screen:screen,point:Point(r.maxX-150,r.midY-45),direction:Point(-18,-10)) }
        DispatchQueue.main.asyncAfter(deadline:.now()+0.5) { [self] in
            transition.sending(screen:screen,edge:.right,point:p,progress:0.9,direction:Point(18,8))
        }
        DispatchQueue.main.asyncAfter(deadline:.now()+0.7) { [self] in transition.sent() }
        DispatchQueue.main.asyncAfter(deadline:.now()+1.1) { exit(0) }
    }
}
