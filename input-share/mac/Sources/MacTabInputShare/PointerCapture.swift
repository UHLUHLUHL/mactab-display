import AppKit
import InputShareCore

@_silgen_name("CGSMainConnectionID")
private func CGSMainConnectionID() -> UInt32
@_silgen_name("CGSSetConnectionProperty")
private func CGSSetConnectionProperty(_ cid: UInt32, _ target: UInt32, _ key: CFString, _ value: CFTypeRef) -> Int32

/// Quartz hide/disassociate requires a foreground application. A transparent key window
/// owns input while Android is active, so gestures cannot reach the previously focused app.
final class PointerCapture {
    var onWarp: ((Point, Point) -> Void)?
    private var window: CaptureWindow?
    private var previousApp: NSRunningApplication?
    private var generation = 0
    private var hiddenDisplay: CGDirectDisplayID?
    private var hidNSCursor = false
    private var disconnected = false
    private var parkingPoint = CGPoint.zero
    private var configuredConnection = false
    private(set) var engaged = false

    private func ensureWindow(frame: NSRect) -> (CaptureWindow, CaptureView) {
        if let w = window, let v = w.contentView as? CaptureView {
            if w.frame != frame {
                w.setFrame(frame, display: false)
                v.frame = NSRect(origin: .zero, size: frame.size)
            }
            return (w, v)
        }
        let w = CaptureWindow(contentRect:frame,styleMask:.borderless,backing:.buffered,defer:false)
        w.title = DesktopBuild.standalone ? "Windows 입력 제어" : "Galaxy Tab 입력 제어"
        // Non-zero minimal alpha keeps WindowServer cursor hit-testing on this window instead of passing through.
        w.isOpaque = false; w.backgroundColor = NSColor(white:0,alpha:0.004); w.hasShadow = false
        w.level = NSWindow.Level(rawValue:NSWindow.Level.statusBar.rawValue+2)
        w.isReleasedWhenClosed = false
        w.collectionBehavior = [.canJoinAllSpaces,.fullScreenAuxiliary,.stationary,.ignoresCycle]
        w.tabbingMode = .disallowed
        let view = CaptureView(frame:NSRect(origin:.zero,size:frame.size))
        w.contentView = view
        window = w
        return (w, view)
    }

    func acquire(screen: MacScreen, completion: @escaping (Bool) -> Void) {
        generation += 1; let g = generation
        previousApp = NSWorkspace.shared.frontmostApplication
        let primaryHeight = CGDisplayBounds(CGMainDisplayID()).height
        let r = screen.bounds
        let frame = NSRect(x:r.x,y:primaryHeight-r.maxY,width:r.width,height:r.height)
        let (w, view) = ensureWindow(frame: frame)
        let current = CGEvent(source:nil)?.location ?? CGPoint(x:r.center.x,y:r.center.y)
        let clamped = CGPoint(x:min(r.maxX-2,max(r.x+2,current.x)),y:min(r.maxY-2,max(r.y+2,current.y)))
        parkingPoint = DesktopBuild.standalone ? CGPoint(x:r.center.x,y:r.center.y) : clamped
        if !configuredConnection {
            let cid = CGSMainConnectionID()
            _ = CGSSetConnectionProperty(cid, cid, "SetsCursorInBackground" as CFString, kCFBooleanTrue)
            configuredConnection = true
        }
        view.applyEmptyCursor()
        if !DesktopBuild.standalone {
            if !hidNSCursor { NSCursor.hide(); hidNSCursor = true }
            if !disconnected, CGAssociateMouseAndMouseCursorPosition(0) == .success { disconnected = true }
            if hiddenDisplay == nil, CGDisplayHideCursor(screen.id) == .success { hiddenDisplay = screen.id }
        }
        w.makeKeyAndOrderFront(nil)
        if !NSApp.isActive {
            NSApp.activate(ignoringOtherApps:true)
        }
        let deadline = ProcessInfo.processInfo.systemUptime + 0.15
        func attempt() {
            guard self.generation == g else { return }
            if NSApp.isActive {
                w.makeKey()
                view.applyEmptyCursor()
                if !self.hidNSCursor { NSCursor.hide(); self.hidNSCursor = true }
                if !self.disconnected {
                    guard CGAssociateMouseAndMouseCursorPosition(0) == .success else { self.rollbackPreAcquire(); completion(false); return }
                    self.disconnected = true
                }
                if self.hiddenDisplay == nil {
                    guard CGDisplayHideCursor(screen.id) == .success else { self.rollbackPreAcquire(); completion(false); return }
                    self.hiddenDisplay = screen.id
                }
                self.engaged = true
                if let p = CGEvent(source:nil)?.location, hypot(p.x-self.parkingPoint.x,p.y-self.parkingPoint.y) > 0.5 {
                    self.warp(to:self.parkingPoint)
                }
                completion(true)
            } else if ProcessInfo.processInfo.systemUptime < deadline {
                DispatchQueue.main.asyncAfter(deadline:.now()+0.002,execute:attempt)
            } else {
                self.rollbackPreAcquire()
                completion(false)
            }
        }
        attempt()
    }

    private func rollbackPreAcquire() {
        if disconnected { CGAssociateMouseAndMouseCursorPosition(1); disconnected = false }
        if let hiddenDisplay { CGDisplayShowCursor(hiddenDisplay); self.hiddenDisplay = nil }
        if hidNSCursor { NSCursor.unhide(); hidNSCursor = false }
        window?.orderOut(nil)
        previousApp = nil
    }

    func hold() {
        guard engaged, NSApp.isActive else { return }
        (window?.contentView as? CaptureView)?.applyEmptyCursorOnly()
        if let p = CGEvent(source:nil)?.location, hypot(p.x-parkingPoint.x,p.y-parkingPoint.y) > 1 {
            warp(to:parkingPoint)
        }
    }

    func release(at point: Point?) {
        generation += 1
        let restoreFocus = NSApp.isActive
        if disconnected { CGAssociateMouseAndMouseCursorPosition(1); disconnected = false }
        if let point, window != nil { warp(to:CGPoint(x:point.x,y:point.y)) }
        if let hiddenDisplay { CGDisplayShowCursor(hiddenDisplay); self.hiddenDisplay = nil }
        if hidNSCursor { NSCursor.unhide(); hidNSCursor = false }
        NSCursor.arrow.set()
        engaged = false
        window?.orderOut(nil)
        if restoreFocus, let previousApp, previousApp.processIdentifier != ProcessInfo.processInfo.processIdentifier, !previousApp.isTerminated {
            previousApp.activate(options:[])
        }
        previousApp = nil
    }
    private func warp(to point: CGPoint) {
        if let old = CGEvent(source:nil)?.location {
            onWarp?(Point(old.x,old.y),Point(point.x,point.y))
        }
        CGWarpMouseCursorPosition(point)
    }
}

private final class CaptureWindow: NSWindow {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
}

private final class CaptureView: NSView {
    private let emptyCursor: NSCursor = {
        let image = NSImage(size:NSSize(width:16,height:16),flipped:false) { rect in
            NSColor.clear.setFill()
            rect.fill()
            return true
        }
        return NSCursor(image:image,hotSpot:.zero)
    }()
    override var acceptsFirstResponder: Bool { true }
    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        trackingAreas.forEach(removeTrackingArea)
        addTrackingArea(NSTrackingArea(rect:.zero,options:[.cursorUpdate,.mouseMoved,.activeAlways,.inVisibleRect],owner:self,userInfo:nil))
    }
    override func resetCursorRects() { addCursorRect(bounds,cursor:emptyCursor) }
    override func cursorUpdate(with event:NSEvent) { emptyCursor.set() }
    override func mouseMoved(with event:NSEvent) { emptyCursor.set() }
    func applyEmptyCursor() {
        window?.invalidateCursorRects(for:self)
        emptyCursor.set()
    }
    func applyEmptyCursorOnly() {
        emptyCursor.set()
    }
    override func scrollWheel(with event:NSEvent) {}
    override func swipe(with event:NSEvent) {}
    override func magnify(with event:NSEvent) {}
    override func rotate(with event:NSEvent) {}
    override func smartMagnify(with event:NSEvent) {}
    override func beginGesture(with event:NSEvent) {}
    override func endGesture(with event:NSEvent) {}
    override func touchesBegan(with event:NSEvent) {}
    override func touchesMoved(with event:NSEvent) {}
    override func touchesEnded(with event:NSEvent) {}
    override func touchesCancelled(with event:NSEvent) {}
    override func pressureChange(with event:NSEvent) {}
    override func keyDown(with event:NSEvent) {}
    override func keyUp(with event:NSEvent) {}
    override func mouseDown(with event:NSEvent) {}
    override func rightMouseDown(with event:NSEvent) {}
    override func otherMouseDown(with event:NSEvent) {}
}
