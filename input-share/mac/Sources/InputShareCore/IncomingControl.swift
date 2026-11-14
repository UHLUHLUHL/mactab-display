import Foundation

/// The receiving half of a desktop peer. Source epochs never share an identity
/// with the independent outbound Ownership state machine.
public struct IncomingControl {
    public private(set) var active = false
    public private(set) var epoch: UInt64 = 0
    private var newest: UInt64 = 0
    private var sequence: UInt64 = 0
    public init() {}
    public mutating func enter(epoch: UInt64) -> Bool {
        guard epoch > newest else { return false }
        newest = epoch; self.epoch = epoch; sequence = 0; active = true
        return true
    }
    public mutating func input(epoch: UInt64, sequence: UInt64) -> Bool {
        guard active, self.epoch == epoch, sequence > self.sequence else { return false }
        self.sequence = sequence
        return true
    }
    public func matches(_ epoch: UInt64) -> Bool { active && self.epoch == epoch }
    public mutating func leave() { active = false; epoch = 0; sequence = 0 }
    public mutating func reconnect() { self = IncomingControl() }
}
