import AppKit
import Foundation
import IOKit.hid
import os
import InputShareCore

private struct MTPoint {
    var x: Float
    var y: Float
}

private struct MTVector {
    var pos: MTPoint
    var vel: MTPoint
}

private struct MTTouch {
    var frame: Int32
    var timestamp: Double
    var identifier: Int32
    var state: Int32
    var fingerNumber: Int32
    var handID: Int32
    var normalized: MTVector
    var size: Float
    var zero1: Int32
    var angle: Float
    var majorAxis: Float
    var minorAxis: Float
    var absolute: MTVector
    var zero2: Int32
    var zero3: Int32
    var density: Float
}

private struct MTRawContact {
    let rawId: Int32
    let state: Int32
    let x: Double
    let y: Double
}

private typealias MTContactCallback = @convention(c) (
    UnsafeMutableRawPointer?, UnsafeMutableRawPointer?, Int32, Double, Int32
) -> Int32

private final class MTCallbackBridge {
    struct Box { weak var manager: TrackpadManager? }
    static let lock = OSAllocatedUnfairLock<Box>(initialState: Box())
}

private func mtContactHandler(
    _ device: UnsafeMutableRawPointer?,
    _ data: UnsafeMutableRawPointer?,
    _ numFingers: Int32,
    _ timestamp: Double,
    _ frame: Int32
) -> Int32 {
    guard let manager = MTCallbackBridge.lock.withLock({ $0.manager }) else { return 0 }
    manager.ingestFromMTThread(data: data, count: max(0, Int(numFingers)), timestamp: timestamp)
    return 0
}

/// Reads raw multi-finger contacts from the built-in MacBook trackpad without interfering with external mice.
final class TrackpadManager {
    static let maxX = 1600.0
    static let maxY = 1000.0

    struct Frame {
        /// Each item: [contactId(0..31), tip(0|1), x(0..1600), y(0..1000)]
        let contacts: [[Int]]
        let scanTime100Us: Int
        let button: Bool
        let singleFingerDelta: Point?
    }

    var onFrame: ((Frame) -> Void)?

    private typealias CreateListFn = @convention(c) () -> Unmanaged<CFArray>?
    private typealias CreateDefaultFn = @convention(c) () -> UnsafeMutableRawPointer?
    private typealias IsBuiltInFn = @convention(c) (UnsafeMutableRawPointer) -> Bool
    private typealias RegisterFn = @convention(c) (UnsafeMutableRawPointer, MTContactCallback) -> Void
    private typealias UnregisterFn = @convention(c) (UnsafeMutableRawPointer, MTContactCallback) -> Void
    private typealias StartFn = @convention(c) (UnsafeMutableRawPointer, Int32) -> Int32
    private typealias StopFn = @convention(c) (UnsafeMutableRawPointer) -> Int32

    // CGEvent carries the HID sender even when Quartz also synthesizes a mouse event
    // for a multitouch frame. Look up its registry entry once per device.
    private typealias CopyHIDEvent = @convention(c) (CGEvent) -> Unmanaged<CFTypeRef>?
    private typealias SenderID = @convention(c) (CFTypeRef) -> UInt64
    private let copyHIDEvent: CopyHIDEvent? = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "CGEventCopyIOHIDEvent")
        .map { unsafeBitCast($0, to: CopyHIDEvent.self) }
    private let senderID: SenderID? = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "IOHIDEventGetSenderID")
        .map { unsafeBitCast($0, to: SenderID.self) }
    private var builtInSenders: [UInt64: Bool] = [:]
    private let mtHandle: UnsafeMutableRawPointer?
    private var devices: [UnsafeMutableRawPointer] = []
    private var retainedList: CFArray?
    private var retainedDefault: CFTypeRef?
    private var started = false
    private var loggedTouch = false

    static var hasListenPermission: Bool {
        IOHIDCheckAccess(kIOHIDRequestTypeListenEvent) == kIOHIDAccessTypeGranted
    }

    @discardableResult
    static func requestListenPermission() -> Bool {
        IOHIDRequestAccess(kIOHIDRequestTypeListenEvent)
    }

    private struct ActivityState {
        var activeCount = 0
        var lastTouchUptime = 0.0
        var emitFrames = false
        var sentEmptyLift = true
    }

    // Immediately updated on MT thread so CGEventTap can distinguish trackpad vs wireless mouse cleanly.
    private let activityLock = OSAllocatedUnfairLock(initialState: ActivityState())

    // Main-thread state for outgoing UHID Touchpad frames.
    private var activeById: [Int32: (hidId: Int, x: Int, y: Int, rawX: Double, rawY: Double)] = [:]
    private var prevSingleId: Int32?
    private var prevSinglePos: Point?
    private var lastScanTime = 0
    private var lastNonEmpty = false
    var physicalButton = false

    var hasDevice: Bool { !devices.isEmpty }

    init() {
        mtHandle = dlopen("/System/Library/PrivateFrameworks/MultitouchSupport.framework/MultitouchSupport", RTLD_NOW)
    }

    deinit {
        stop()
        if let mtHandle { dlclose(mtHandle) }
    }

    func start() {
        guard !started, let h = mtHandle else { return }
        guard let fReg = dlsym(h, "MTRegisterContactFrameCallback"),
              let fStart = dlsym(h, "MTDeviceStart") else { return }
        let reg = unsafeBitCast(fReg, to: RegisterFn.self)
        let startFn = unsafeBitCast(fStart, to: StartFn.self)

        devices = discoverBuiltInDevices(handle: h)
        guard !devices.isEmpty else {
            HandoffTrace.write("mt start no built-in devices")
            return
        }
        MTCallbackBridge.lock.withLock { $0.manager = self }
        for dev in devices {
            reg(dev, mtContactHandler)
            let rc = startFn(dev, 0)
            HandoffTrace.write("mt device start rc=\(rc) listenAccess=\(Self.hasListenPermission)")
        }
        started = true
    }

    func stop() {
        guard started, let h = mtHandle else { return }
        if let fUnreg = dlsym(h, "MTUnregisterContactFrameCallback"),
           let fStop = dlsym(h, "MTDeviceStop") {
            let unreg = unsafeBitCast(fUnreg, to: UnregisterFn.self)
            let stopFn = unsafeBitCast(fStop, to: StopFn.self)
            for dev in devices {
                unreg(dev, mtContactHandler)
                _ = stopFn(dev)
            }
        }
        MTCallbackBridge.lock.withLock { if $0.manager === self { $0.manager = nil } }
        devices.removeAll()
        retainedList = nil
        retainedDefault = nil
        started = false
        loggedTouch = false
        resetRemoteState()
        activityLock.withLock { $0 = ActivityState() }
    }

    func setEmitFrames(_ emit: Bool) {
        let becameEnabled = activityLock.withLock { state -> Bool in
            let was = state.emitFrames
            state.emitFrames = emit
            if emit && !was { state.sentEmptyLift = true }
            return emit && !was
        }
        if becameEnabled {
            prevSingleId = nil
            prevSinglePos = nil
        }
    }

    func ownsPointerEvent(_ event: CGEvent, now: Double) -> Bool {
        guard isActive(now: now) || physicalButton else { return false }
        if let hid = copyHIDEvent?(event)?.takeRetainedValue(), let id = senderID?(hid), id != 0 {
            if let known = builtInSenders[id] { return known }
            let entry = IOServiceGetMatchingService(kIOMainPortDefault, IORegistryEntryIDMatching(id))
            if entry != 0 {
                defer { IOObjectRelease(entry) }
                var isTrackpad = false
                // The sender may be the multitouch event service or its parent HID device.
                if let builtIn = IORegistryEntrySearchCFProperty(entry, kIOServicePlane, "Built-In" as CFString,
                    kCFAllocatorDefault, IOOptionBits(kIORegistryIterateParents | kIORegistryIterateRecursively)) as? NSNumber {
                    let product = IORegistryEntrySearchCFProperty(entry, kIOServicePlane, "Product" as CFString,
                        kCFAllocatorDefault, IOOptionBits(kIORegistryIterateParents | kIORegistryIterateRecursively)) as? String
                    isTrackpad = builtIn.boolValue && (IOObjectConformsTo(entry, "AppleMultitouchDevice") != 0 ||
                        product?.localizedCaseInsensitiveContains("trackpad") == true)
                }
                if builtInSenders.count < 64 { builtInSenders[id] = isTrackpad }
                return isTrackpad
            }
        }
        // Quartz marks synthesized touch mouse events even on systems without a usable sender ID.
        return event.type != .scrollWheel &&
            event.getIntegerValueField(.mouseEventSubtype) == Int64(NSEvent.EventSubtype.touch.rawValue)
    }

    private func isActive(now: Double) -> Bool {
        activityLock.withLock { $0.activeCount > 0 || ($0.lastTouchUptime > 0 && now - $0.lastTouchUptime < 0.08) }
    }

    func resetRemoteState() {
        activeById.removeAll()
        prevSingleId = nil
        prevSinglePos = nil
        physicalButton = false
        lastNonEmpty = false
    }

    func pushButtonState(_ down: Bool) {
        physicalButton = down
        var contacts: [[Int]] = []
        contacts.reserveCapacity(min(5, activeById.count))
        for (_, v) in activeById.prefix(5) {
            contacts.append([v.hidId, 1, v.x, v.y])
        }
        lastScanTime = (lastScanTime + 10) & 0xffff
        lastNonEmpty = !contacts.isEmpty
        onFrame?(Frame(contacts: contacts, scanTime100Us: lastScanTime, button: physicalButton, singleFingerDelta: nil))
    }

    fileprivate func ingestFromMTThread(data: UnsafeMutableRawPointer?, count n: Int, timestamp: Double) {
        var touchingCount = 0
        var hasRelease = false
        let touchesPtr = (n > 0 && data != nil) ? data!.bindMemory(to: MTTouch.self, capacity: n) : nil
        if let touchesPtr {
            for i in 0..<n {
                let s = touchesPtr[i].state
                if s == 3 || s == 4 { touchingCount += 1 }
                else if s == 5 { hasRelease = true }
            }
        }
        let activeTouches = touchingCount
        let releasedTouch = hasRelease
        let uptime = activeTouches > 0 ? ProcessInfo.processInfo.systemUptime : 0.0
        let shouldDispatch = activityLock.withLock { state -> Bool in
            state.activeCount = activeTouches
            if activeTouches > 0 { state.lastTouchUptime = uptime }
            guard state.emitFrames else {
                state.sentEmptyLift = true
                return false
            }
            if activeTouches == 0 && !releasedTouch {
                if state.sentEmptyLift { return false }
                state.sentEmptyLift = true
                return true
            }
            state.sentEmptyLift = false
            return true
        }
        guard shouldDispatch else { return }
        var list: [MTRawContact] = []
        if let touchesPtr {
            list.reserveCapacity(n)
            for i in 0..<n {
                let t = touchesPtr[i]
                list.append(MTRawContact(
                    rawId: t.identifier,
                    state: t.state,
                    x: Double(t.normalized.pos.x),
                    y: Double(t.normalized.pos.y)
                ))
            }
        }
        DispatchQueue.main.async { [weak self] in
            self?.processMain(list, timestamp: timestamp)
        }
    }

    private func processMain(_ touches: [MTRawContact], timestamp: Double) {
        guard started, activityLock.withLock({ $0.emitFrames }) else { return }
        if !loggedTouch, !touches.isEmpty {
            loggedTouch = true
            let summary = touches.prefix(5).map { "\($0.rawId):\($0.state)@(\(String(format: "%.2f", $0.x)),\(String(format: "%.2f", $0.y)))" }.joined(separator: ",")
            HandoffTrace.write("mt first touches=[\(summary)]")
        }
        var scanTime = Int((timestamp * 10_000.0).rounded(.towardZero)) & 0xffff
        if scanTime == lastScanTime { scanTime = (scanTime + 1) & 0xffff }
        lastScanTime = scanTime

        var touching: [(rawId: Int32, hidId: Int, x: Int, y: Int, rawX: Double, rawY: Double)] = []
        var breakById: [Int32: (x: Int, y: Int)] = [:]
        for t in touches {
            let sx = scaledX(t.x)
            let sy = scaledY(t.y)
            if t.state == 3 || t.state == 4 {
                if touching.count < 5 {
                    touching.append((t.rawId, Int(t.rawId & 0x1f), sx, sy, t.x, t.y))
                }
            } else if t.state == 5 {
                breakById[t.rawId] = (sx, sy)
            }
        }

        // Compute normalized delta only for clean single-finger trackpad motion (used for Android -> Mac edge exit).
        var singleDelta: Point?
        if touching.count == 1 {
            let f = touching[0]
            if prevSingleId == f.rawId, let prev = prevSinglePos {
                let dx = f.rawX - prev.x
                let dy = -(f.rawY - prev.y) // normalized.y is bottom-to-top; screen delta.y is top-to-bottom.
                if abs(dx) > 0.0003 || abs(dy) > 0.0003 {
                    singleDelta = Point(dx * 1000.0, dy * 1000.0)
                    prevSinglePos = Point(f.rawX, f.rawY)
                }
            } else {
                prevSingleId = f.rawId
                prevSinglePos = Point(f.rawX, f.rawY)
            }
        } else {
            prevSingleId = nil
            prevSinglePos = nil
        }

        let currentIds = Set(touching.map(\.rawId))
        var contacts: [[Int]] = []
        contacts.reserveCapacity(5)
        var nextActive: [Int32: (hidId: Int, x: Int, y: Int, rawX: Double, rawY: Double)] = [:]
        for f in touching {
            contacts.append([f.hidId, 1, f.x, f.y])
            nextActive[f.rawId] = (f.hidId, f.x, f.y, f.rawX, f.rawY)
        }
        // Explicitly send tip=0 for any lifted finger so Linux hid-multitouch ends its slot cleanly.
        for (rawId, prev) in activeById where !currentIds.contains(rawId) {
            guard contacts.count < 5 else { break }
            let pos = breakById[rawId] ?? (prev.x, prev.y)
            contacts.append([prev.hidId, 0, pos.x, pos.y])
        }
        activeById = nextActive

        if contacts.isEmpty {
            if lastNonEmpty {
                lastNonEmpty = false
                onFrame?(Frame(contacts: [], scanTime100Us: scanTime, button: physicalButton, singleFingerDelta: nil))
            }
            return
        }

        lastNonEmpty = true
        onFrame?(Frame(contacts: contacts, scanTime100Us: scanTime, button: physicalButton, singleFingerDelta: singleDelta))

        if touching.isEmpty {
            lastNonEmpty = false
            lastScanTime = (scanTime + 10) & 0xffff
            onFrame?(Frame(contacts: [], scanTime100Us: lastScanTime, button: physicalButton, singleFingerDelta: nil))
        }
    }

    private func discoverBuiltInDevices(handle: UnsafeMutableRawPointer) -> [UnsafeMutableRawPointer] {
        var result: [UnsafeMutableRawPointer] = []
        retainedList = nil
        if let fList = dlsym(handle, "MTDeviceCreateList"),
           let fBuiltIn = dlsym(handle, "MTDeviceIsBuiltIn") {
            let createList = unsafeBitCast(fList, to: CreateListFn.self)
            let isBuiltIn = unsafeBitCast(fBuiltIn, to: IsBuiltInFn.self)
            if let arr = createList()?.takeRetainedValue() {
                retainedList = arr
                for i in 0..<CFArrayGetCount(arr) {
                    if let p = CFArrayGetValueAtIndex(arr, i) {
                        let dev = UnsafeMutableRawPointer(mutating: p)
                        if isBuiltIn(dev) { result.append(dev) }
                    }
                }
            }
        }
        if result.isEmpty, let fDefault = dlsym(handle, "MTDeviceCreateDefault") {
            let createDefault = unsafeBitCast(fDefault, to: CreateDefaultFn.self)
            if let dev = createDefault() {
                retainedDefault = Unmanaged<CFTypeRef>.fromOpaque(dev).takeRetainedValue()
                result.append(dev)
            }
        }
        return result
    }

    private func scaledX(_ normX: Double) -> Int {
        let clamped = min(1.0, max(0.0, normX))
        return Int((clamped * TrackpadManager.maxX).rounded())
    }

    private func scaledY(_ normY: Double) -> Int {
        // MacBook trackpad normalized Y is 0 (bottom) .. 1 (top); Precision Touchpad HID Y is top-to-bottom.
        let clamped = min(1.0, max(0.0, normY))
        return Int(((1.0 - clamped) * TrackpadManager.maxY).rounded())
    }
}
