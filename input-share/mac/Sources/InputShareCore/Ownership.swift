import Foundation

public struct Ownership {
    public enum State: Equatable { case local, entering, remote }
    public private(set) var state: State = .local
    public private(set) var epoch: UInt64 = 0
    public private(set) var sequence: UInt64 = 0
    public private(set) var changedAt: TimeInterval = 0
    public private(set) var heardAt: TimeInterval = 0
    private var entryDeadline: TimeInterval = 0
    public init() {}
    /// The Shizuku worker can outlive the Mac input helper.
    public mutating func resume(after remoteEpoch: UInt64) {
        if state == .local { epoch = max(epoch, remoteEpoch) }
    }
    public mutating func enter(now: TimeInterval) -> UInt64 {
        epoch &+= 1; if epoch == 0 { epoch = 1 }
        entryDeadline = now + 0.25
        sequence = 0; state = .entering; changedAt = now; heardAt = now
        return epoch
    }
    /// Give Android its own acknowledgement window after Quartz has captured the pointer.
    public mutating func tabletRequestSent(now: TimeInterval) {
        guard state == .entering, now <= entryDeadline else { return }
        entryDeadline = min(changedAt + 0.4, now + 0.25)
    }
    @discardableResult public mutating func acknowledge(epoch: UInt64, now: TimeInterval) -> Bool {
        guard state == .entering, self.epoch == epoch, !timedOut(now: now) else { return false }
        state = .remote; heardAt = now; changedAt = now; return true
    }
    public mutating func heard(now: TimeInterval) { heardAt = now }
    public mutating func nextSequence() -> UInt64 { sequence &+= 1; return sequence }
    public mutating func leave(now: TimeInterval) { state = .local; changedAt = now }
    public func timedOut(now: TimeInterval) -> Bool {
        switch state {
        case .local: return false
        case .entering: return now > entryDeadline
        case .remote: return now - heardAt > 1.5
        }
    }
}
