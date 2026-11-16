import Foundation

/// Converts shortcut modifiers only on the remote-input path. App switching
/// stays latched until its physical modifier is released, including Tab key-up.
public struct DesktopShortcutMapping {
    private var appSwitch = false
    public init() {}
    public mutating func reset() { appSwitch = false }
    public mutating func macToWindows(_ raw:UInt8, tab:Bool, enabled:Bool) -> UInt8 {
        guard enabled else {appSwitch = false;return raw}
        let command = raw & 0x88
        if command == 0 {appSwitch = false} else if tab {appSwitch = true}
        return (raw & ~0x88) | (appSwitch ? command >> 1 : command >> 3)
    }
    public mutating func windowsToMac(_ raw:[UInt8], enabled:Bool) -> [UInt8] {
        guard raw.count == 8 else{return raw}
        guard enabled else {appSwitch = false;return raw}
        let modifiers = raw[0], alt = modifiers & 0x44
        if alt == 0 {appSwitch = false} else if raw.dropFirst(2).contains(0x2b) {appSwitch = true}
        var next = raw
        next[0] = (modifiers & 0x22) | ((modifiers & 0x11) << 3) | ((modifiers & 0x88) >> 3)
            | (appSwitch ? alt << 1 : alt)
        return next
    }
}
