/// One deferred paste per physical V press, including reports that arrive
/// after the transfer completed but before V was released.
public struct PasteShortcutGate {
    public private(set) var isHeld = false
    public init() {}
    public mutating func reset() { isHeld = false }
    public mutating func filter(_ report: [UInt8], modifierMask: UInt8, prepare: () -> Bool) -> [UInt8] {
        guard report.count == 8 else { return report }
        guard report.dropFirst(2).contains(0x19) else { isHeld = false; return report }
        let shortcut = report[0] & modifierMask != 0 && report[0] & ~modifierMask == 0
        guard isHeld || (shortcut && prepare()) else { return report }
        isHeld = true
        return report.enumerated().map { $0.offset >= 2 && $0.element == 0x19 ? 0 : $0.element }
    }
}
