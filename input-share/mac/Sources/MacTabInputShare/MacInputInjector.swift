import AppKit
import Carbon
import CoreGraphics
import InputShareCore

/// Injects incoming remote mouse/scroll/keyboard events from Windows into macOS (Windows -> Mac direction).
final class MacInputInjector {
    var onWarp: ((Point, Point) -> Void)?
    static let injectedUserData: Int64 = 0x4D54_494E // "MTIN"

    private static let hidToMacKeyCode: [UInt8: CGKeyCode] = {
        var map: [UInt8: CGKeyCode] = [:]
        for (macKey, hid) in KeyMap.usage {
            if map[hid] == nil {
                map[hid] = CGKeyCode(macKey)
            }
        }
        map[0x39] = CGKeyCode(57) // Caps Lock
        return map
    }()

    private(set) var active = false
    private(set) var epoch: UInt64 = 0
    private(set) var targetScreen = MacScreen(id: 0, bounds: Rect(0, 0, 1440, 900), name: "Mac")
    private var cursor = Point(0, 0)
    private var buttons = 0
    private var exitAccum = 0.0
    private var prevKeyReport: [UInt8] = Array(repeating: 0, count: 8)
    private var lastCommandAsControl = true
    private var shortcuts = DesktopShortcutMapping()
    var position: Point { cursor }
    private var pasteGate = PasteShortcutGate()
    var hasHeldInput: Bool { active && (buttons != 0 || pasteGate.isHeld || prevKeyReport.contains { $0 != 0 }) }
    var preparePaste: (() -> Bool)?

    func enter(epoch: UInt64, edge: Edge, position: Double, screen: MacScreen) {
        releaseAllKeys()
        releaseAllButtons()
        self.active = true
        self.epoch = epoch
        self.targetScreen = screen
        self.buttons = 0
        self.exitAccum = 0

        let b = screen.bounds
        let clamped = min(0.98, max(0.02, position))
        switch edge {
        case .left:
            cursor = Point(b.x + 4, b.y + b.height * clamped)
        case .right:
            cursor = Point(b.maxX - 4, b.y + b.height * clamped)
        case .top:
            cursor = Point(b.x + b.width * clamped, b.y + 4)
        case .bottom:
            cursor = Point(b.x + b.width * clamped, b.maxY - 4)
        }
        if let previous = CGEvent(source: nil)?.location { onWarp?(Point(previous.x, previous.y), cursor) }
        CGWarpMouseCursorPosition(CGPoint(x: cursor.x, y: cursor.y))
        CGAssociateMouseAndMouseCursorPosition(1)
    }

    func leave() {
        releaseAllKeys()
        releaseAllButtons()
        active = false
        exitAccum = 0
    }

    /// Applies pointer delta & button state. Returns normalized exit position (0..1) if cursor pushed back into Windows edge.
    func notePhysicalPosition(_ position: CGPoint) { if active { cursor = Point(position.x, position.y) } }
    func handlePointer(dx: Double, dy: Double, newButtons: Int, screen: MacScreen, returnEdge: Edge,
                       screens: [MacScreen] = [], bridges: [EdgeBridge] = [], requiresBridge: Bool = false) -> (exited: Bool, position: Double, edge: Edge?, monitorID: String?) {
        guard active, dx.isFinite, dy.isFinite else { return (false, 0.5, nil, nil) }
        let available = screens.isEmpty ? [screen] : screens
        let currentScreen = available.first { cursor.x >= $0.bounds.x && cursor.x < $0.bounds.maxX && cursor.y >= $0.bounds.y && cursor.y < $0.bounds.maxY } ?? screen
        targetScreen = currentScreen
        let b = currentScreen.bounds
        let matchingBridges = bridges.filter { bridge in
            guard bridge.macScreenID == currentScreen.id else { return false }
            let fraction = (bridge.macEdge == .left || bridge.macEdge == .right) ? (cursor.y-b.y)/b.height : (cursor.x-b.x)/b.width
            guard fraction >= bridge.macMin-0.01, fraction <= bridge.macMax+0.01 else { return false }
            switch bridge.macEdge {
            case .left: return cursor.x <= b.x+2 && dx < 0
            case .right: return cursor.x >= b.maxX-2 && dx > 0
            case .top: return cursor.y <= b.y+2 && dy < 0
            case .bottom: return cursor.y >= b.maxY-2 && dy > 0
            }
        }
        let bridge = matchingBridges.first
        let returnEdge = bridge?.macEdge ?? returnEdge

        // Check if pushing past the returnEdge when no buttons are held
        if newButtons == 0 && buttons == 0 && !pasteGate.isHeld && prevKeyReport.allSatisfy({ $0 == 0 }) && ((!requiresBridge && bridges.isEmpty) || bridge != nil) {
            let atEdge: Bool
            let outward: Double
            let pos: Double
            switch returnEdge {
            case .left:
                atEdge = cursor.x <= b.x + 2
                outward = -dx
                pos = (cursor.y - b.y) / max(1.0, b.height)
            case .right:
                atEdge = cursor.x >= b.maxX - 2
                outward = dx
                pos = (cursor.y - b.y) / max(1.0, b.height)
            case .top:
                atEdge = cursor.y <= b.y + 2
                outward = -dy
                pos = (cursor.x - b.x) / max(1.0, b.width)
            case .bottom:
                atEdge = cursor.y >= b.maxY - 2
                outward = dy
                pos = (cursor.x - b.x) / max(1.0, b.width)
            }
            if atEdge && outward > 0 {
                exitAccum += outward
                if exitAccum >= 24.0 {
                    leave()
                    return (true, min(0.98, max(0.02, pos)), returnEdge, bridge?.winMonitor.id)
                }
            } else if !atEdge {
                exitAccum = 0
            }
        } else {
            exitAccum = 0
        }

        let desired = Point(cursor.x + dx, cursor.y + dy)
        let candidates = available.map { screen -> Point in
            Point(min(screen.bounds.maxX-1, max(screen.bounds.x, desired.x)),
                  min(screen.bounds.maxY-1, max(screen.bounds.y, desired.y)))
        }
        cursor = candidates.min { a, b in hypot(a.x-desired.x,a.y-desired.y) < hypot(b.x-desired.x,b.y-desired.y) } ?? desired
        let cgPt = CGPoint(x: cursor.x, y: cursor.y)

        if dx != 0 || dy != 0 {
            let moveType: CGEventType
            if (newButtons & 1) != 0 {
                moveType = .leftMouseDragged
            } else if (newButtons & 2) != 0 {
                moveType = .rightMouseDragged
            } else if (newButtons & 0x1C) != 0 {
                moveType = .otherMouseDragged
            } else {
                moveType = .mouseMoved
            }
            let mouseButton: CGMouseButton = (newButtons & 2) != 0 ? .right : ((newButtons & 0x1c) != 0 ? .center : .left)
            if let ev = CGEvent(mouseEventSource: nil, mouseType: moveType, mouseCursorPosition: cgPt, mouseButton: mouseButton) {
                ev.setIntegerValueField(.mouseEventDeltaX, value: Int64(dx.rounded()))
                ev.setIntegerValueField(.mouseEventDeltaY, value: Int64(dy.rounded()))
                ev.setIntegerValueField(.eventSourceUserData, value: Self.injectedUserData)
                ev.post(tap: .cghidEventTap)
            }
        }

        let changed = buttons ^ newButtons
        if changed != 0 {
            postButtonChanges(changed: changed, newButtons: newButtons, at: cgPt)
            buttons = newButtons
        }
        return (false, 0.5, nil, nil)
    }

    func handleScroll(x: Double, y: Double) {
        guard active else { return }
        let wy = Int32((y * 3.0).rounded())
        let wx = Int32((x * 3.0).rounded())
        guard wy != 0 || wx != 0 else { return }
        if let ev = CGEvent(scrollWheelEvent2Source: nil, units: .line, wheelCount: 2, wheel1: wy, wheel2: wx, wheel3: 0) {
            ev.setIntegerValueField(.eventSourceUserData, value: Self.injectedUserData)
            ev.post(tap: .cgSessionEventTap)
        }
    }

    func handleKeyboardReport(_ rawReport: [Int], commandAsControl: Bool, repeatUsage: Int = 0) {
        guard active, rawReport.count >= 8 else { return }
        lastCommandAsControl = commandAsControl
        var next = rawReport.prefix(8).map { UInt8(clamping: $0) }
        let pasteModifiers: UInt8 = commandAsControl ? 0x11 : 0x88
        let prepare = preparePaste
        next = pasteGate.filter(next,modifierMask:pasteModifiers) { prepare?() ?? false }
        let remapped = DesktopBuild.standalone
        if remapped {next = shortcuts.windowsToMac(Array(next),enabled:commandAsControl)}
        lastCommandAsControl = remapped ? false : commandAsControl
        applyKeyboardDiff(from: prevKeyReport, to: Array(next), commandAsControl: lastCommandAsControl)
        prevKeyReport = Array(next)
        if repeatUsage > 1, repeatUsage < 256, next.dropFirst(2).contains(UInt8(repeatUsage)),
           let key = Self.hidToMacKeyCode[UInt8(repeatUsage)] {
            let event = CGEvent(keyboardEventSource: nil, virtualKey: key, keyDown: true)
            event?.flags = flagsForModifierByte(next[0], commandAsControl: lastCommandAsControl)
            event?.setIntegerValueField(.keyboardEventAutorepeat, value: 1)
            event?.setIntegerValueField(.eventSourceUserData, value: Self.injectedUserData)
            event?.post(tap: .cghidEventTap)
        }
    }

    private func applyKeyboardDiff(from prev: [UInt8], to next: [UInt8], commandAsControl: Bool) {
        let prevMod = prev[0]
        let nextMod = next[0]
        let nextFlags = flagsForModifierByte(nextMod, commandAsControl: commandAsControl)

        // 1. Modifier transitions
        if prevMod != nextMod {
            var runningMod = prevMod
            for bit in 0..<8 {
                let mask = UInt8(1 << bit)
                let was = (prevMod & mask) != 0
                let now = (nextMod & mask) != 0
                guard was != now else { continue }
                if now { runningMod |= mask } else { runningMod &= ~mask }
                let modKey = macModifierKeyCode(bit: bit, commandAsControl: commandAsControl)
                let runningFlags = flagsForModifierByte(runningMod, commandAsControl: commandAsControl)
                postModifierEvent(vk: modKey, flags: runningFlags)
            }
        }

        let prevKeys = prev[2..<8].filter { $0 > 1 }
        let nextKeys = next[2..<8].filter { $0 > 1 }

        // 2. Released keys
        for hid in prevKeys where !nextKeys.contains(hid) {
            if hid == 0x90 { continue } // Handled as one-shot toggle on keyDown
            if let vk = Self.hidToMacKeyCode[hid] {
                postKeyEvent(vk: vk, down: false, flags: nextFlags)
            }
        }

        // 3. Pressed keys
        for hid in nextKeys where !prevKeys.contains(hid) {
            if hid == 0x90 {
                if !toggleKoreanEnglishInputSource() {
                    postKeyEvent(vk: CGKeyCode(104), down: true, flags: nextFlags)
                    postKeyEvent(vk: CGKeyCode(104), down: false, flags: nextFlags)
                }
                continue
            }
            if let vk = Self.hidToMacKeyCode[hid] {
                postKeyEvent(vk: vk, down: true, flags: nextFlags)
            }
        }
    }

    private func macModifierKeyCode(bit: Int, commandAsControl: Bool) -> CGKeyCode {
        switch bit {
        case 0: return CGKeyCode(commandAsControl ? 55 : 59) // Left Ctrl -> Left Cmd / Left Ctrl
        case 1: return CGKeyCode(56)                         // Left Shift
        case 2: return CGKeyCode(58)                         // Left Option
        case 3: return CGKeyCode(commandAsControl ? 59 : 55) // Left Win -> Left Ctrl / Left Cmd
        case 4: return CGKeyCode(commandAsControl ? 54 : 62) // Right Ctrl -> Right Cmd / Right Ctrl
        case 5: return CGKeyCode(60)                         // Right Shift
        case 6: return CGKeyCode(61)                         // Right Option
        case 7: return CGKeyCode(commandAsControl ? 62 : 54) // Right Win -> Right Ctrl / Right Cmd
        default: return CGKeyCode(59)
        }
    }

    private func flagsForModifierByte(_ mod: UInt8, commandAsControl: Bool) -> CGEventFlags {
        var flags: CGEventFlags = []
        if (mod & 0x22) != 0 { flags.insert(.maskShift) }
        if (mod & 0x44) != 0 { flags.insert(.maskAlternate) }
        let hasCtrl = (mod & 0x11) != 0
        let hasWin = (mod & 0x88) != 0
        if commandAsControl {
            if hasCtrl { flags.insert(.maskCommand) }
            if hasWin { flags.insert(.maskControl) }
        } else {
            if hasCtrl { flags.insert(.maskControl) }
            if hasWin { flags.insert(.maskCommand) }
        }
        return flags
    }

    private func postModifierEvent(vk: CGKeyCode, flags: CGEventFlags) {
        guard let ev = CGEvent(keyboardEventSource: nil, virtualKey: vk, keyDown: true) else { return }
        ev.type = .flagsChanged
        ev.flags = flags
        ev.setIntegerValueField(.eventSourceUserData, value: Self.injectedUserData)
        ev.post(tap: .cghidEventTap)
    }

    private func postKeyEvent(vk: CGKeyCode, down: Bool, flags: CGEventFlags) {
        guard let ev = CGEvent(keyboardEventSource: nil, virtualKey: vk, keyDown: down) else { return }
        ev.flags = flags
        ev.setIntegerValueField(.eventSourceUserData, value: Self.injectedUserData)
        ev.post(tap: .cghidEventTap)
    }

    private func releaseAllKeys() {
        shortcuts.reset()
        pasteGate.reset()
        let zero = Array(repeating: UInt8(0), count: 8)
        if prevKeyReport != zero {
            applyKeyboardDiff(from: prevKeyReport, to: zero, commandAsControl: lastCommandAsControl)
            prevKeyReport = zero
        }
    }

    private func toggleKoreanEnglishInputSource() -> Bool {
        let cur = TISCopyCurrentKeyboardInputSource().takeRetainedValue()
        guard let rawCurID = TISGetInputSourceProperty(cur, kTISPropertyInputSourceID) else { return false }
        let curID = Unmanaged<CFString>.fromOpaque(rawCurID).takeUnretainedValue() as String

        let filter: [String: Any] = [
            kTISPropertyInputSourceCategory as String: kTISCategoryKeyboardInputSource as String,
            kTISPropertyInputSourceIsSelectCapable as String: true,
            kTISPropertyInputSourceIsEnabled as String: true,
        ]
        guard let list = TISCreateInputSourceList(filter as CFDictionary, false)?.takeRetainedValue() as? [TISInputSource] else {
            return false
        }

        let isKorean = curID.contains("Korean") || curID.contains("Hangul")
        var candidate: TISInputSource?
        for src in list {
            guard let rawID = TISGetInputSourceProperty(src, kTISPropertyInputSourceID) else { continue }
            let id = Unmanaged<CFString>.fromOpaque(rawID).takeUnretainedValue() as String
            if isKorean {
                if !id.contains("Korean") && !id.contains("Hangul") {
                    candidate = src
                    if id.contains("ABC") || id.contains("US") || id.contains("Roman") { break }
                }
            } else {
                if id.contains("Korean") || id.contains("Hangul") {
                    candidate = src
                    if id.contains("2SetKorean") { break }
                }
            }
        }
        guard let target = candidate else { return false }
        return TISSelectInputSource(target) == noErr
    }

    private func releaseAllButtons() {
        guard buttons != 0 else { return }
        postButtonChanges(changed: buttons, newButtons: 0, at: CGPoint(x: cursor.x, y: cursor.y))
        buttons = 0
    }

    private func postButtonChanges(changed: Int, newButtons: Int, at pt: CGPoint) {
        for bit in 0..<5 where (changed & (1 << bit)) != 0 {
            let down = (newButtons & (1 << bit)) != 0
            let type: CGEventType
            let btn: CGMouseButton
            switch bit {
            case 0:
                type = down ? .leftMouseDown : .leftMouseUp
                btn = .left
            case 1:
                type = down ? .rightMouseDown : .rightMouseUp
                btn = .right
            default:
                type = down ? .otherMouseDown : .otherMouseUp
                btn = .center
            }
            if let ev = CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: pt, mouseButton: btn) {
                if bit >= 2 {
                    ev.setIntegerValueField(.mouseEventButtonNumber, value: Int64(bit))
                }
                ev.setIntegerValueField(.eventSourceUserData, value: Self.injectedUserData)
                ev.post(tap: .cghidEventTap)
            }
        }
    }
}
