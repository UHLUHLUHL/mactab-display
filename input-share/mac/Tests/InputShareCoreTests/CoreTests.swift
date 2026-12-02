import Foundation
import InputShareCore

final class CoreTests {
    let mac = Rect(-1440, 100, 1440, 900)
    func testAllEdgesRoundTripWithActualCoordinates() {
        for edge in Edge.allCases {
            var l = Layout(); l.edge = edge
            let p: Point, outward: Point, remoteEdge: Point, reverse: Point
            switch edge {
            case .right: p = Point(-1,550); outward = Point(2,0); remoteEdge = Point(0,924); reverse = Point(-2,0)
            case .left: p = Point(-1440,550); outward = Point(-2,0); remoteEdge = Point(2959,924); reverse = Point(2,0)
            case .top: p = Point(-720,100); outward = Point(0,-2); remoteEdge = Point(1480,1847); reverse = Point(0,2)
            case .bottom: p = Point(-720,999); outward = Point(0,2); remoteEdge = Point(1480,0); reverse = Point(0,-2)
            }
            checkNotNil(l.entry(at:p, delta:outward, mac:mac, width:2960, height:1848))
            checkNotNil(l.exit(at:remoteEdge, delta:reverse, mac:mac, width:2960, height:1848))
            checkNil(l.exit(at:Point(1480,924), delta:reverse, mac:mac, width:2960, height:1848))
        }
    }
    func testOffsetOnlyOpensSharedSpan() {
        var l = Layout(); l.offset = 0.7
        checkNil(l.entry(at:Point(-1,200), delta:Point(1,0), mac:mac, width:2960, height:1848))
        checkNotNil(l.entry(at:Point(-1,950), delta:Point(1,0), mac:mac, width:2960, height:1848))
        checkNil(l.entry(at:Point(-1,950), delta:Point(-1,0), mac:mac, width:2960, height:1848))
    }
    func testPortraitAndNegativeDesktopOrigin() {
        let l = Layout(); let t = l.tabletRect(mac:mac, width:1848, height:2960)
        checkEqual(t.x,0); checkLess(t.width,t.height)
        let entry = l.entry(at:Point(-1,550),delta:Point(1,0),mac:mac,width:1848,height:2960)
        checkEqual(entry?.y,1480)
    }
    func testStaleAcknowledgementCannotStealOwnership() {
        var o = Ownership(); let old = o.enter(now:0); o.leave(now:0.01)
        let new = o.enter(now:0.02)
        checkFalse(o.acknowledge(epoch:old,now:0.03))
        checkTrue(o.acknowledge(epoch:new,now:0.04))
        checkFalse(o.timedOut(now:1.4)); checkTrue(o.timedOut(now:1.6))
        o.leave(now:1.6); checkFalse(o.acknowledge(epoch:new,now:1.7))
    }
    func testEntryDeadlineAndSequenceReset() {
        var o = Ownership(); _ = o.enter(now:1)
        checkTrue(o.timedOut(now:1.3)); checkFalse(o.acknowledge(epoch:o.epoch,now:1.3)); checkEqual(o.nextSequence(),1)
        _ = o.enter(now:2); checkEqual(o.nextSequence(),1)
        o.tabletRequestSent(now: 2.14)
        checkTrue(o.acknowledge(epoch: o.epoch, now: 2.255))
        _ = o.enter(now: 3)
        o.tabletRequestSent(now: 3.2)
        checkTrue(o.timedOut(now: 3.401))
        _ = o.enter(now: 4)
        o.tabletRequestSent(now: 4.26)
        checkTrue(o.timedOut(now: 4.26))
    }
    func testKeyboardChordsReleaseAndRollover() {
        var k = KeyboardState(); k.modifiers = 3
        k.key(4,down:true); k.key(4,down:true); k.key(5,down:true)
        checkEqual(k.report,[3,0,4,5,0,0,0,0])
        k.key(4,down:false); checkEqual(k.report,[3,0,5,0,0,0,0,0])
        for u in UInt8(6)...UInt8(11) { k.key(u,down:true) }
        checkEqual(k.report,[3,0,1,1,1,1,1,1])
        k.release(); checkEqual(k.report,Array(repeating:0,count:8))
    }
    func testEdgeRequiresContinuedPushAndCancelsStaleContact() {
        var p = EdgePush()
        checkFalse(p.push(outward:200,now:0)) // One fast collision never hands off.
        checkFalse(p.push(outward:12,now:0.01))
        checkFalse(p.push(outward:12,now:0.02))
        checkTrue(p.push(outward:1,now:0.04))
        checkFalse(p.push(outward:-1,now:0.05)); checkEqual(p.progress,0)
        checkFalse(p.push(outward:12,now:1)); checkFalse(p.push(outward:12,now:1.01))
        checkFalse(p.push(outward:100,now:1.3)); checkEqual(p.progress,0)
        p.reset(); checkEqual(p.lastContact,0)
    }
    func testWarpDisplacementNeverBecomesRemoteMotionOrReturnIntent() {
        var f = WarpMotion()
        f.record(from:Point(0,599),to:Point(960,540))
        checkEqual(f.filter(Point(-9,-1)),Point(-9,-1))
        // Captured regression: entering left produced a spurious +885 report.
        let corrected = f.filter(Point(885,-58))
        checkEqual(corrected,Point(-75,1))
        var l = Layout(); l.edge = .left
        checkNil(l.exit(at:Point(2959,1092),delta:corrected,mac:Rect(0,0,1920,1080),width:2960,height:1848))
        checkEqual(f.filter(Point(12,0)),Point(12,0))
        // Return warp must not immediately re-enter the remote screen either.
        f.record(from:Point(960,540),to:Point(3,500))
        checkEqual(f.filter(Point(-952,-40)),Point(5,0))
        checkEqual(f.pending,Point(0,0))
    }
    func testTabletEntryMotion() {
        var budget = EntryMotionBudget()
        checkNil(budget.take(Point(0, 2640), sampleTime: 1, acknowledgement: 25_000_000))
        checkEqual(budget.take(Point(0, 3), sampleTime: 24_000_000, acknowledgement: 25_000_000), Point(0, 3))
        checkEqual(budget.take(Point(0, -2640), sampleTime: 25_000_000, acknowledgement: 25_000_000), Point(0, -9))
        checkNil(budget.take(Point(0, 20), sampleTime: 25_000_000, acknowledgement: 25_000_000))
        var owner = Ownership()
        owner.resume(after: 720)
        checkEqual(owner.enter(now: 1), 721)
    }

    func testSlowBoundaryPushToleratesHorizontalStalls() {
        var l = Layout(); l.edge = .bottom
        checkNotNil(l.boundaryPoint(at:Point(-720,999),mac:mac,width:2960,height:1848))
        checkNil(l.boundaryPoint(at:Point(-720,990),mac:mac,width:2960,height:1848))

        var p = EdgePush()
        checkFalse(p.pushSmooth(outward:1.5,atBoundary:true,now:0))
        checkFalse(p.pushSmooth(outward:0,atBoundary:true,now:0.25)) // slow sideways slide holds progress
        checkLess(0.0, p.progress)
        checkFalse(p.pushSmooth(outward:1.5,atBoundary:true,now:0.50))
        checkTrue(p.pushSmooth(outward:2.0,atBoundary:true,now:0.75)) // commits cleanly on slow nudges
        checkFalse(p.pushSmooth(outward:8,atBoundary:false,now:0.80))
        checkEqual(p.progress, 0)
        checkTrue(p.pushSmooth(outward:5.0,atBoundary:true,now:0.90)) // immediate dual-monitor style crossing
    }

    func testEdgeSendFastCommitShowsAcceptCrestAndSmoothRetract() {
        var s = EdgeSendState()
        let initial = s.beginOrUpdateSending(pos: 420, progress: 1.0, tilt: 0.25, directionMagnitude: 14.0)
        checkTrue(initial.depth >= 14.0 && initial.depth <= 16.0)
        checkTrue(initial.halfSpan >= 76.0)
        checkTrue(initial.coreAlpha >= 0.88)
        checkTrue(initial.chevronAlpha >= 0.80)
        checkEqual(initial.tailBulge, 0)

        // Commit on the same frame; 45ms hitch clamped to 20ms must still enter Phase A flash & chevron.
        s.finishSending()
        let firstTick = s.step(dt: 0.045)
        checkFalse(firstTick.finished)
        checkTrue(firstTick.chevronAlpha > 0.5)

        var maxChevronAlpha = firstTick.chevronAlpha
        var minChevronOffset = firstTick.chevronOffset
        var frames = [firstTick]
        for _ in 0..<28 {
            let f = s.step(dt: 0.012)
            frames.append(f)
            maxChevronAlpha = max(maxChevronAlpha, f.chevronAlpha)
            minChevronOffset = min(minChevronOffset, f.chevronOffset)
            if f.finished { break }
        }
        checkTrue(maxChevronAlpha > 0.8)
        checkTrue(minChevronOffset < 0) // Outward chevron exits past the bezel edge
        checkTrue(frames.last?.finished == true)

        // Half-span must zip-close monotonically during Phase B (after 36ms) without expanding back.
        if let zipStart = frames.firstIndex(where: { $0.chevronOffset < 4.5 }) {
            var prevSpan = frames[zipStart].halfSpan
            for f in frames[(zipStart + 1)...] where !f.finished {
                checkTrue(f.halfSpan <= prevSpan + 0.001)
                prevSpan = f.halfSpan
            }
        }
    }

    func testEdgeSendContinuityAcrossSlowCancelAndReturnTail() {
        // 1. Slow push -> finishSending: first step must stay continuous with last sending frame.
        var slow = EdgeSendState()
        _ = slow.beginOrUpdateSending(pos: 360, progress: 0.3, tilt: 0.4, directionMagnitude: 2.0)
        _ = slow.step(dt: 0.016)
        _ = slow.beginOrUpdateSending(pos: 362, progress: 0.7, tilt: 0.45, directionMagnitude: 2.0)
        _ = slow.step(dt: 0.016)
        _ = slow.beginOrUpdateSending(pos: 365, progress: 1.0, tilt: 0.5, directionMagnitude: 2.0)
        let beforeRelease = slow.step(dt: 0.016)
        slow.finishSending()
        let releaseFirst = slow.step(dt: 0.001)
        checkTrue(abs(releaseFirst.depth - beforeRelease.depth) < 0.8)
        checkTrue(abs(releaseFirst.halfSpan - beforeRelease.halfSpan) < 2.0)
        checkTrue(abs(releaseFirst.coreAlpha - beforeRelease.coreAlpha) < 0.06)

        // 2. Partial push -> cancelSending: decays smoothly to zero over 110ms.
        var cancel = EdgeSendState()
        _ = cancel.beginOrUpdateSending(pos: 200, progress: 0.6, tilt: -0.2, directionMagnitude: 4.0)
        let preCancel = cancel.step(dt: 0.020)
        let atCancel = cancel.cancelSending()
        checkTrue(abs(atCancel.depth - preCancel.depth) < 0.001)
        var lastCancel = atCancel
        for _ in 0..<24 {
            lastCancel = cancel.step(dt: 0.010)
            if lastCancel.finished { break }
        }
        checkTrue(lastCancel.finished)
        checkEqual(lastCancel.depth, 0)

        // 3. Re-entry on top of a return-emerge tail consumes tail once and collapses it smoothly.
        var tail = EdgeSendState()
        tail.seedFromReceive(along: 300, halfSpan: 104, bulge: 18.9, skew: 0, bodyAlpha: 0.78)
        let reenter = tail.beginOrUpdateSending(pos: 304, progress: 1.0, tilt: 0.15, directionMagnitude: 12.0)
        checkEqual(reenter.tailBulge, 18.9)
        checkTrue(reenter.depth >= 14.0)
        let afterTail = tail.step(dt: 0.016)
        checkLess(afterTail.tailBulge, reenter.tailBulge)
        // Subsequent sending update must not re-seed the old tail.
        let repeatSend = tail.beginOrUpdateSending(pos: 306, progress: 1.0, tilt: 0.15, directionMagnitude: 12.0)
        checkLess(repeatSend.tailBulge, 18.9)
        tail.finishSending()
        var lastTail = repeatSend
        for _ in 0..<35 {
            lastTail = tail.step(dt: 0.012)
            if lastTail.finished { break }
        }
        checkTrue(lastTail.finished)
    }

    func testWarpMotionExpirationAndReset() {
        var w = WarpMotion()
        w.record(from: Point(0, 500), to: Point(500, 500), now: 10.0)
        checkEqual(w.filter(Point(480, 0), now: 10.20), Point(480, 0)) // expired after 150ms TTL
        w.record(from: Point(0, 500), to: Point(500, 500), now: 20.0)
        w.reset()
        checkEqual(w.filter(Point(480, 0), now: 20.02), Point(480, 0))
    }
}

private func check(_ ok: Bool, _ message: String, file: StaticString, line: UInt) {
    if !ok { fatalError(message, file:file, line:line) }
}
private func checkTrue(_ value: Bool, file: StaticString = #filePath, line: UInt = #line) { check(value,"Expected true",file:file,line:line) }
private func checkFalse(_ value: Bool, file: StaticString = #filePath, line: UInt = #line) { check(!value,"Expected false",file:file,line:line) }
private func checkNil<T>(_ value: T?, file: StaticString = #filePath, line: UInt = #line) { check(value == nil,"Expected nil",file:file,line:line) }
private func checkNotNil<T>(_ value: T?, file: StaticString = #filePath, line: UInt = #line) { check(value != nil,"Expected value",file:file,line:line) }
private func checkEqual<T: Equatable>(_ a: T, _ b: T, file: StaticString = #filePath, line: UInt = #line) { check(a == b,"Expected \(b), got \(a)",file:file,line:line) }
private func checkLess<T: Comparable>(_ a: T, _ b: T, file: StaticString = #filePath, line: UInt = #line) { check(a < b,"Expected \(a) < \(b)",file:file,line:line) }

@main
enum CoreChecks {
    static func main() {
        let t = CoreTests()
        t.testAllEdgesRoundTripWithActualCoordinates()
        t.testOffsetOnlyOpensSharedSpan()
        t.testPortraitAndNegativeDesktopOrigin()
        t.testStaleAcknowledgementCannotStealOwnership()
        t.testEntryDeadlineAndSequenceReset()
        t.testKeyboardChordsReleaseAndRollover()
        t.testEdgeRequiresContinuedPushAndCancelsStaleContact()
        t.testWarpDisplacementNeverBecomesRemoteMotionOrReturnIntent()
        t.testSlowBoundaryPushToleratesHorizontalStalls()
        t.testTabletEntryMotion()
        t.testEdgeSendFastCommitShowsAcceptCrestAndSmoothRetract()
        t.testEdgeSendContinuityAcrossSlowCancelAndReturnTail()
        t.testWarpMotionExpirationAndReset()
        print("PASS: 13 core checks (four edges, offsets, portrait, ownership, deadlines, keyboard, edge push, slow boundary, warp TTL, edge slit)")
    }
}
