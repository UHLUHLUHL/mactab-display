import AppKit
import ApplicationServices
import InputShareCore

struct MacScreen {
    let id: CGDirectDisplayID
    let bounds: Rect
    let name: String
}

/// The host integration surface is start/stop plus status/settings; no existing MacTab types.
final class ShareController {
    var onUpdate: (() -> Void)?
    private(set) var status = "갤럭시탭을 선택하고 연결하세요"
    private(set) var enabled = false
    private(set) var ready = false
    private(set) var tabletLocked = false
    private(set) var lastDiscoveredCount: Int?
    private(set) var lastFailureKind: String?
    private(set) var tabletWidth: Double = 2960, tabletHeight: Double = 1848
    private(set) var tabletPoint = Point(0, 0)
    var selectedDevice: TabletDevice?
    let settings = UserDefaults(suiteName: "com.androidmac.mactab.inputshare.settings")!
    var layout = Layout() { didSet { rebuildDisplayCache(); save(); onUpdate?() } }
    var pointerSpeed = 0.4 { didSet { save() } }
    var scrollSpeed = 1.0 { didSet { save() } }
    var reverseScroll = false { didSet { save() } }
    var commandAsControl = true { didSet { save() } }
    var capsAsLanguage = true { didSet { save() } }
    var autoConnect = true { didSet { save(); syncWatchdog(); onUpdate?() } }
    var autoReconnect = true { didSet { save() } }
    var hasPermission: Bool { AXIsProcessTrusted() }
    var hasTrackpadPermission: Bool { TrackpadManager.hasListenPermission }
    var isRemote: Bool { owner.state == .remote }
    var isEntering: Bool { owner.state == .entering }
    private let transport = ADBTransport()
    private var owner = Ownership()
    private var keyboard = KeyboardState()
    private let trackpad = TrackpadManager()
    private let gestureTypes: Set<UInt32> = [18, 19, 20, 29, 30, 31, 32, 33, 34, 37]
    private var tap: CFMachPort?
    private var tapSource: CFRunLoopSource?
    private var watchdog: Timer?
    private var watchdogInterval: Double?
    private var cachedScreens: [MacScreen] = []
    private var cachedMacScreen = MacScreen(id: 0, bounds: Rect(0, 0, 1440, 900), name: "Mac")
    private var cachedTabletRect = Rect(0, 0, 296, 185)
    private var cachedValidLayout = true
    private var pointerNearEdge = false
    private let capture = PointerCapture()
    private let transition = EdgeTransition()
    private var edgePush = EdgePush()
    private var warpMotion = WarpMotion()
    private var entryPoint: Point?
    private var buttons = 0
    private var localKeys = Set<UInt16>()
    private var pending: [(CGEventType, CGEvent)] = []
    private var pendingTrackpad: [TrackpadManager.Frame] = []
    private var entryFlags: CGEventFlags = []
    private var capsLock = false
    private var fractionX = 0.0, fractionY = 0.0
    private var lastReceive = 0.0
    private var lastCursorAt = 0.0
    private var lastMotionTrace = 0.0
    private var tabletOverlay = false
    private var lastPreviewAt = 0.0
    private var stableDeviceID: String?
    private var reconnectAttempt = 0
    private var retryGeneration = 0
    private var manualStop = false
    private var autoProbeInFlight = false
    private var lastAutoProbeAt = 0.0
    private var observations: [NSObjectProtocol] = []
    private var now: Double { ProcessInfo.processInfo.systemUptime }

    init() {
        if let data = settings.data(forKey: "layout"), let stored = try? JSONDecoder().decode(Layout.self, from: data) { layout = stored }
        if settings.object(forKey: "pointerSpeed") != nil { pointerSpeed = settings.double(forKey: "pointerSpeed") }
        if settings.object(forKey: "scrollSpeed") != nil { scrollSpeed = settings.double(forKey: "scrollSpeed") }
        if settings.object(forKey: "commandAsControl") != nil { commandAsControl = settings.bool(forKey: "commandAsControl") }
        if settings.object(forKey: "capsAsLanguage") != nil { capsAsLanguage = settings.bool(forKey: "capsAsLanguage") }
        if settings.object(forKey: "autoConnect") != nil { autoConnect = settings.bool(forKey: "autoConnect") }
        if settings.object(forKey: "autoReconnect") != nil { autoReconnect = settings.bool(forKey: "autoReconnect") }
        reverseScroll = settings.bool(forKey: "reverseScroll")
        transport.onMessage = { [weak self] in self?.receive($0) }
        transport.onStatus = { [weak self] text in self?.setStatus(text) }
        transport.onFailure = { [weak self] text in self?.failed(text) }
        capture.onWarp = { [weak self] from, to in
            self?.warpMotion.record(from:from,to:to)
            HandoffTrace.write("warp from=\(from) to=\(to)")
        }
        trackpad.onFrame = { [weak self] frame in
            self?.handleTrackpadFrame(frame)
        }
        rebuildDisplayCache()
        syncWatchdog()
        let workspace = NSWorkspace.shared.notificationCenter
        for name in [NSWorkspace.willSleepNotification, NSWorkspace.sessionDidResignActiveNotification] {
            observations.append(workspace.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in self?.stop(manual: false) })
        }
        observations.append(NotificationCenter.default.addObserver(forName: NSApplication.didChangeScreenParametersNotification, object: nil, queue: .main) { [weak self] _ in
            self?.rebuildDisplayCache()
            self?.returnToMac(reason: "화면 구성이 바뀌어 Mac으로 돌아왔습니다")
            self?.onUpdate?()
        })
        observations.append(NotificationCenter.default.addObserver(forName: NSApplication.didResignActiveNotification, object: nil, queue: .main) { [weak self] _ in
            guard let self, self.capture.engaged else { return }
            self.returnToMac(reason:"Mac 앱으로 전환해 입력 공유를 되돌렸습니다")
        })
    }

    deinit {
        watchdog?.invalidate()
        let workspace = NSWorkspace.shared.notificationCenter
        for obs in observations {
            NotificationCenter.default.removeObserver(obs)
            workspace.removeObserver(obs)
        }
    }

    var screens: [MacScreen] { cachedScreens }
    var macScreen: MacScreen { cachedMacScreen }
    var tabletRect: Rect { cachedTabletRect }
    var validLayout: Bool { cachedValidLayout }

    private func rebuildDisplayCache() {
        let currentScreens: [MacScreen] = NSScreen.screens.compactMap { screen in
            guard let id = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? UInt32 else { return nil }
            let r = CGDisplayBounds(id)
            return MacScreen(id: id, bounds: Rect(r.minX, r.minY, r.width, r.height), name: screen.localizedName)
        }
        cachedScreens = currentScreens
        cachedMacScreen = currentScreens.first(where: { $0.id == layout.displayID })
            ?? currentScreens.first(where: { $0.id == CGMainDisplayID() })
            ?? MacScreen(id: 0, bounds: Rect(0, 0, 1440, 900), name: "Mac")
        let t = layout.tabletRect(mac: cachedMacScreen.bounds, width: tabletWidth, height: tabletHeight)
        cachedTabletRect = t
        cachedValidLayout = !currentScreens.contains { s in
            let r = s.bounds
            return min(t.maxX, r.maxX) - max(t.x, r.x) > 1 && min(t.maxY, r.maxY) - max(t.y, r.y) > 1
        }
        if let p = CGEvent(source: nil)?.location {
            updatePointerProximity(Point(p.x, p.y))
        }
    }

    private func edgeDistance(point p: Point, bounds r: Rect) -> Double {
        switch layout.edge {
        case .left: return abs(p.x - r.x)
        case .right: return abs(r.maxX - p.x)
        case .top: return abs(p.y - r.y)
        case .bottom: return abs(r.maxY - p.y)
        }
    }

    private func updatePointerProximity(_ p: Point) {
        let d = edgeDistance(point: p, bounds: cachedMacScreen.bounds)
        let activePush = edgePush.lastContact > 0
        let nextNear = pointerNearEdge ? (d <= 64 || activePush) : (d <= 40 || activePush)
        if nextNear != pointerNearEdge {
            pointerNearEdge = nextNear
            syncTrackpadMode()
        }
    }

    private func syncTrackpadMode() {
        trackpad.setEmitFrames(owner.state != .local || pointerNearEdge || edgePush.lastContact > 0)
    }

    private func desiredWatchdogInterval() -> Double? {
        if !enabled {
            return (autoConnect && !manualStop) ? 2.5 : nil
        }
        if !ready || tap == nil { return 0.15 }
        if owner.state != .local || capture.engaged || edgePush.lastContact > 0 { return 0.05 }
        return 1.0
    }

    private func syncWatchdog() {
        let desired = desiredWatchdogInterval()
        guard desired != watchdogInterval else { return }
        watchdog?.invalidate(); watchdog = nil
        watchdogInterval = desired
        guard let desired else { return }
        let timer = Timer.scheduledTimer(withTimeInterval: desired, repeats: true) { [weak self] _ in self?.tick() }
        timer.tolerance = desired >= 1.0 ? min(0.5, desired * 0.2) : (desired >= 0.1 ? 0.03 : 0.005)
        watchdog = timer
    }

    func start() {
        guard let device = selectedDevice else { setStatus("먼저 Galaxy Tab을 선택하세요"); return }
        manualStop = false
        lastFailureKind = nil
        enabled = true; ready = false; retryGeneration += 1; reconnectAttempt = 0
        stableDeviceID = nil
        returnToMac(); setStatus("갤탭에 연결 중")
        transport.start(device: device)
        syncWatchdog()
    }
    func stop(manual: Bool = true) {
        manualStop = manual
        lastFailureKind = nil
        enabled = false; ready = false; retryGeneration += 1
        returnToMac(); transport.stop(); removeTap(); setStatus("입력 공유가 중지됐습니다")
        syncWatchdog()
    }
    func noteDiscovered(_ devices: [TabletDevice]) {
        lastDiscoveredCount = devices.count
        onUpdate?()
    }
    func connectPreferred(preferredModel: String? = nil) {
        if enabled && ready {
            lastFailureKind = nil
            onUpdate?()
            return
        }
        manualStop = false
        lastFailureKind = nil
        setStatus("연결 가능한 갤럭시탭을 찾는 중")
        ADBTransport.devices { [weak self] result in
            guard let self else { return }
            switch result {
            case .failure(let error):
                self.lastDiscoveredCount = 0
                self.lastFailureKind = "need_adb"
                self.setStatus(error.localizedDescription)
            case .success(let list):
                self.lastDiscoveredCount = list.count
                guard !list.isEmpty else {
                    self.enabled = false
                    self.ready = false
                    self.lastFailureKind = "need_adb"
                    self.setStatus("연결된 기기 없음 · 갤탭의 무선 디버깅 확인")
                    self.syncWatchdog()
                    return
                }
                let normalized = preferredModel?.replacingOccurrences(of: "-", with: "_")
                if let current = self.selectedDevice, list.contains(where: { $0.serial == current.serial }) {
                    self.selectedDevice = current
                } else if let normalized, let matched = list.first(where: { $0.model.caseInsensitiveCompare(normalized) == .orderedSame }) {
                    self.selectedDevice = matched
                } else {
                    self.selectedDevice = list.first(where: { $0.model.hasPrefix("SM_X") }) ?? list[0]
                }
                self.start()
            }
        }
    }
    func autoConnectIfDiscovered(_ devices: [TabletDevice]) {
        lastDiscoveredCount = devices.count
        guard autoConnect, !enabled, !manualStop, !devices.isEmpty else { return }
        if selectedDevice == nil || !devices.contains(where: { $0.serial == selectedDevice?.serial }) {
            selectedDevice = devices.first(where: { $0.model.hasPrefix("SM_X") }) ?? devices[0]
        }
        start()
    }
    func requestPermission() {
        if !hasPermission {
            let key = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
            _ = AXIsProcessTrustedWithOptions([key: true] as CFDictionary)
            if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility") { NSWorkspace.shared.open(url) }
            return
        }
        if !hasTrackpadPermission {
            _ = TrackpadManager.requestListenPermission()
            if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent") { NSWorkspace.shared.open(url) }
        }
        onUpdate?()
    }
    func updateLayout(_ value: Layout) { returnToMac(); layout = value }
    func returnToMac(reason: String? = nil, point: Point? = nil, exitDelta: Point? = nil) {
        let wasSharing = owner.state != .local
        let exitTabletPoint = tabletPoint
        if wasSharing { HandoffTrace.write("return epoch=\(owner.epoch) from=\(owner.state) reason=\(reason ?? "explicit") native=\(tabletPoint) seq=\(owner.sequence)") }
        if wasSharing { transport.send(["type":"leave", "epoch":owner.epoch]) }
        owner.leave(now: now); keyboard.release(); trackpad.resetRemoteState(); buttons = 0; pending.removeAll(); pendingTrackpad.removeAll()
        fractionX = 0; fractionY = 0; transport.setInteractive(false)
        let restore = point ?? entryPoint ?? macScreen.bounds.center
        capture.release(at:wasSharing ? restore : nil)
        if tabletOverlay {
            if wasSharing, enabled, let exitDelta {
                let p = tabletEdgeParams(tabletPos: exitTabletPoint, delta: exitDelta)
                transport.send(["type":"transition","phase":"absorb","edge":p.edge,"position":p.position,"tilt":p.tilt])
            } else {
                transport.send(["type":"transition","phase": enabled ? "cancel" : "hide"])
            }
        }
        edgePush.reset(); entryPoint = nil
        if wasSharing && enabled, let exitDelta {
            transition.returned(screen:macScreen,edge:layout.edge,point:restore,direction:exitDelta)
        } else {
            transition.cancelSending()
        }
        updatePointerProximity(restore)
        syncTrackpadMode()
        syncWatchdog()
        if let reason { setStatus(reason) } else { onUpdate?() }
    }
    private func failed(_ text: String) {
        guard enabled else { return }
        let lower = text.lowercased()
        lastFailureKind = (lower.contains("무선 디버깅") || lower.contains("adb") || lower.contains("offline") || lower.contains("not found") || lower.contains("no device")) ? "need_adb" : "error"
        ready = false; returnToMac(); removeTap(); syncWatchdog(); setStatus(text)
        guard autoReconnect, let target = selectedDevice else { return }
        reconnectAttempt += 1; retryGeneration += 1; let retry = retryGeneration
        let delay = min(15.0, pow(2, Double(min(4, reconnectAttempt - 1))))
        DispatchQueue.main.asyncAfter(deadline: .now() + delay) { [weak self] in
            guard let self, self.enabled, self.retryGeneration == retry else { return }
            ADBTransport.resolve(target:target,deviceID:self.stableDeviceID) { [weak self] result in
                guard let self, self.enabled, self.retryGeneration == retry else { return }
                if case .success(let d) = result, let d {
                    self.lastFailureKind = nil
                    self.selectedDevice = d
                    self.setStatus("갤탭에 다시 연결 중"); self.transport.start(device:d)
                } else {
                    self.lastDiscoveredCount = 0
                    self.lastFailureKind = "need_adb"
                    self.failed("갤탭 연결을 기다리는 중 · 무선 디버깅을 확인하세요")
                }
            }
        }
    }
    private func receive(_ m: [String:Any]) {
        guard enabled, let type = m["type"] as? String else { return }
        lastReceive = now; owner.heard(now: now)
        if let w = (m["width"] as? NSNumber)?.doubleValue, let h = (m["height"] as? NSNumber)?.doubleValue, w > 6, h > 6 {
            let changed = w != tabletWidth || h != tabletHeight
            if ready && changed { returnToMac(reason:"갤탭 회전에 맞춰 배치를 갱신했습니다") }
            tabletWidth = w; tabletHeight = h
            if changed { rebuildDisplayCache() }
        }
        if let locked = m["locked"] as? Bool { tabletLocked = locked }
        if let x = (m["x"] as? NSNumber)?.doubleValue, let y = (m["y"] as? NSNumber)?.doubleValue, x.isFinite, y.isFinite {
            tabletPoint = Point(x,y); lastCursorAt = now
        }
        let epoch = (m["epoch"] as? NSNumber)?.uint64Value ?? 0
        switch type {
        case "hello":
            guard m["nativeCursor"] as? Bool == true, (m["protocol"] as? NSNumber)?.intValue == 1 else { failed("이 기기는 정확한 포인터 위치 제어를 지원하지 않습니다"); return }
            lastFailureKind = nil
            if lastDiscoveredCount == nil || lastDiscoveredCount == 0 { lastDiscoveredCount = 1 }
            ready = true; reconnectAttempt = 0; installTap()
            syncWatchdog()
            tabletOverlay = m["edgeOverlay"] as? Bool == true
            stableDeviceID = m["deviceId"] as? String
            let readyText = hasTrackpadPermission ? "준비됨 · 연결된 화면 끝으로 이동하세요" : "준비됨 · 트랙패드 멀티터치를 쓰려면 입력 모니터링 권한을 허용하세요"
            setStatus(hasPermission ? (tabletLocked ? "갤탭 잠금을 풀면 사용할 수 있습니다" : readyText) : "연결됨 · Mac 손쉬운 사용 권한이 필요합니다")
        case "entered":
            guard owner.acknowledge(epoch:epoch,now:now) else { return }
            HandoffTrace.write("entered epoch=\(epoch) native=\(tabletPoint) pending=\(pending.count) focus=\(NSApp.isActive)")
            guard capture.engaged, NSApp.isActive else { returnToMac(reason:"Mac 입력 제어를 확보하지 못해 복귀했습니다"); return }
            trackpad.resetRemoteState()
            capsLock = entryFlags.contains(.maskAlphaShift)
            keyboard.modifiers = modifiers(entryFlags); sendKeyboard()
            let saved = pending; pending.removeAll()
            let savedTrackpad = pendingTrackpad; pendingTrackpad.removeAll()
            for (type,event) in saved where owner.state == .remote { handleRemote(type,event) }
            for frame in savedTrackpad where owner.state == .remote {
                sendInput(["type":"touchpad","c":frame.contacts,"t":frame.scanTime100Us,"b":frame.button ? 1 : 0])
            }
            if owner.state == .remote { setStatus("갤럭시탭 조작 중 · 화면 끝에서 Mac으로 돌아오기") }
        case "rejected":
            if epoch == owner.epoch { returnToMac(reason:"갤탭 진입 보류 · \(reason(m["reason"] as? String))") }
        case "revoked":
            if epoch == owner.epoch { returnToMac(reason:"Mac으로 복귀 · \(reason(m["reason"] as? String))") }
        case "state":
            if tabletLocked && owner.state != .local { returnToMac(reason:"갤탭이 잠겨 Mac으로 돌아왔습니다") }
        case "overlay_unavailable":
            tabletOverlay = false
            HandoffTrace.write("tablet overlay unavailable; Mac edge preview fallback")
        default: break
        }
    }
    private func reason(_ s: String?) -> String {
        switch s {
        case "tablet_locked": return "갤탭 잠금"
        case "lease_expired": return "무선 입력 응답 지연"
        case "display_changed": return "화면 회전 또는 크기 변경"
        case "cursor_alignment_failed": return "포인터 진입 위치 정렬 실패"
        default: return s ?? "연결 상태 변경"
        }
    }
    private func tick() {
        if !enabled {
            if autoConnect, !manualStop, !autoProbeInFlight, now - lastAutoProbeAt >= 2.0 {
                lastAutoProbeAt = now
                autoProbeInFlight = true
                ADBTransport.devices { [weak self] result in
                    guard let self else { return }
                    self.autoProbeInFlight = false
                    if case .success(let list) = result { self.autoConnectIfDiscovered(list) }
                }
            }
            return
        }
        if owner.timedOut(now:now) { returnToMac(reason:"입력 응답이 늦어 Mac으로 돌아왔습니다") }
        if capture.engaged {
            if !NSApp.isActive { returnToMac(reason:"Mac 앱으로 전환해 입력 공유를 되돌렸습니다") }
            else { capture.hold() }
        }
        if owner.state == .local && edgePush.lastContact > 0 && now-edgePush.lastContact > 0.55 {
            edgePush.reset(); transition.cancelSending()
            if tabletOverlay { transport.send(["type":"transition","phase":"cancel"]) }
            syncTrackpadMode(); syncWatchdog()
        }
        let heartbeatTimeout = owner.state == .local ? 4.0 : 2.0
        if ready && lastReceive > 0 && now - lastReceive > heartbeatTimeout {
            transport.stop(); failed("갤탭 응답이 없어 다시 연결합니다"); return
        }
        if ready && tap == nil && hasPermission { installTap(); syncWatchdog(); setStatus("준비됨 · 연결된 화면 끝으로 이동하세요") }
    }
    private func save() {
        settings.set(try? JSONEncoder().encode(layout),forKey:"layout")
        settings.set(pointerSpeed,forKey:"pointerSpeed"); settings.set(scrollSpeed,forKey:"scrollSpeed")
        settings.set(reverseScroll,forKey:"reverseScroll"); settings.set(commandAsControl,forKey:"commandAsControl")
        settings.set(capsAsLanguage,forKey:"capsAsLanguage"); settings.set(autoConnect,forKey:"autoConnect")
        settings.set(autoReconnect,forKey:"autoReconnect")
    }
    private func setStatus(_ text:String) { HandoffTrace.write("status \(text)"); status = text; onUpdate?() }

    private func installTap() {
        guard tap == nil, hasPermission else { return }
        let types: [CGEventType] = [.mouseMoved,.leftMouseDragged,.rightMouseDragged,.otherMouseDragged,
            .leftMouseDown,.leftMouseUp,.rightMouseDown,.rightMouseUp,.otherMouseDown,.otherMouseUp,
            .keyDown,.keyUp,.flagsChanged,.scrollWheel]
        var mask = types.reduce(CGEventMask(0)) { $0 | (1 << $1.rawValue) }
        for raw in gestureTypes { mask |= (1 << CGEventMask(raw)) }
        let ref = Unmanaged.passUnretained(self).toOpaque()
        tap = CGEvent.tapCreate(tap:.cghidEventTap,place:.headInsertEventTap,options:.defaultTap,
            eventsOfInterest:mask,callback:{ _,type,event,context in
                guard let context else { return Unmanaged.passUnretained(event) }
                let owner = Unmanaged<ShareController>.fromOpaque(context).takeUnretainedValue()
                return owner.event(type,event) ? nil : Unmanaged.passUnretained(event)
            },userInfo:ref)
        guard let tap else { setStatus("입력 수집을 시작할 수 없습니다. 손쉬운 사용 권한을 확인하세요."); return }
        tapSource = CFMachPortCreateRunLoopSource(kCFAllocatorDefault,tap,0)
        CFRunLoopAddSource(CFRunLoopGetMain(),tapSource,.commonModes)
        CGEvent.tapEnable(tap:tap,enable:true)
        if let p = CGEvent(source: nil)?.location { updatePointerProximity(Point(p.x, p.y)) }
        syncTrackpadMode()
        trackpad.start()
    }
    private func removeTap() {
        trackpad.stop()
        if let tap { CGEvent.tapEnable(tap:tap,enable:false); CFMachPortInvalidate(tap) }
        if let tapSource { CFRunLoopRemoveSource(CFRunLoopGetMain(),tapSource,.commonModes) }
        tap = nil; tapSource = nil; localKeys.removeAll()
    }
    /// true means the input belongs to Android and must not also reach Mac apps.
    private func event(_ type:CGEventType,_ e:CGEvent) -> Bool {
        if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput {
            returnToMac(reason:"입력 수집이 중단돼 Mac으로 돌아왔습니다")
            if type == .tapDisabledByTimeout, let tap { CGEvent.tapEnable(tap:tap,enable:true) }
            return false
        }
        if [.mouseMoved,.leftMouseDragged,.rightMouseDragged,.otherMouseDragged].contains(type) {
            let raw = Point(e.getDoubleValueField(.mouseEventDeltaX),e.getDoubleValueField(.mouseEventDeltaY))
            let corrected = warpMotion.filter(raw)
            if raw != corrected {
                HandoffTrace.write("warp-corrected raw=\(raw) corrected=\(corrected)")
                e.setDoubleValueField(.mouseEventDeltaX,value:corrected.x)
                e.setDoubleValueField(.mouseEventDeltaY,value:corrected.y)
            }
        }
        let key = UInt16(e.getIntegerValueField(.keyboardEventKeycode))
        if type == .keyDown { localKeys.insert(key) }
        if type == .keyUp { localKeys.remove(key) }
        if type == .keyDown && key == 53 && e.flags.contains([.maskControl,.maskAlternate]) && owner.state != .local {
            returnToMac(reason:"복구 단축키로 Mac에 돌아왔습니다"); return true
        }
        if gestureTypes.contains(type.rawValue) {
            return owner.state != .local
        }
        guard enabled, ready else { return false }
        if owner.state == .entering {
            let trackpadSynthesized = trackpad.isActive(now: now) && [.mouseMoved,.leftMouseDragged,.rightMouseDragged,.otherMouseDragged,.scrollWheel].contains(type)
            if trackpadSynthesized { return true }
            if type == .mouseMoved, let last = pending.last, last.0 == .mouseMoved {
                last.1.setIntegerValueField(.mouseEventDeltaX,value:last.1.getIntegerValueField(.mouseEventDeltaX)+e.getIntegerValueField(.mouseEventDeltaX))
                last.1.setIntegerValueField(.mouseEventDeltaY,value:last.1.getIntegerValueField(.mouseEventDeltaY)+e.getIntegerValueField(.mouseEventDeltaY))
            } else if let copy = e.copy() { pending.append((type,copy)) }
            if pending.count > 64 { returnToMac(reason:"전환 중 입력이 밀려 Mac으로 돌아왔습니다") }
            return true
        }
        if owner.state == .remote { handleRemote(type,e); return true }
        if HandoffTrace.enabled && type == .mouseMoved && now-lastMotionTrace > 0.1 {
            let r = macScreen.bounds, p = e.location
            if min(abs(p.x-r.x),abs(p.x-r.maxX),abs(p.y-r.y),abs(p.y-r.maxY)) < 30 {
                lastMotionTrace = now
                HandoffTrace.write("local edge=\(layout.edge) event=\(p) actual=\(String(describing:CGEvent(source:nil)?.location)) delta=\(e.getDoubleValueField(.mouseEventDeltaX)),\(e.getDoubleValueField(.mouseEventDeltaY))")
            }
        }
        if type == .mouseMoved {
            let p = Point(e.location.x,e.location.y), d = Point(e.getDoubleValueField(.mouseEventDeltaX),e.getDoubleValueField(.mouseEventDeltaY))
            updatePointerProximity(p)
            if transition.isReceiving {
                transition.updateReceive(screen:macScreen,point:p,direction:d)
            }
            if !tabletLocked, validLayout, localKeys.isEmpty,
               let target = layout.boundaryPoint(at:p,mac:macScreen.bounds,width:tabletWidth,height:tabletHeight),
               CGEventSource.buttonState(.combinedSessionState,button:.left) == false,
               CGEventSource.buttonState(.combinedSessionState,button:.right) == false {
                let outward = outwardDelta(d)
                if edgePush.lastContact > 0 || outward > 0 {
                    let wasIdle = edgePush.lastContact == 0
                    let commit = edgePush.pushSmooth(outward:outward,atBoundary:true,now:now)
                    if wasIdle && edgePush.lastContact > 0 { syncTrackpadMode(); syncWatchdog() }
                    if edgePush.lastContact > 0 || commit {
                        previewEdge(at:p,target:target,progress:edgePush.progress,delta:d)
                        if commit { return commitEnter(at:p,target:target,delta:d,flags:e.flags) }
                        return false
                    }
                }
            }
            if edgePush.lastContact > 0 {
                edgePush.reset(); transition.cancelSending()
                if tabletOverlay { transport.send(["type":"transition","phase":"cancel"]) }
                syncTrackpadMode(); syncWatchdog()
            }
        }
        return false
    }
    private func outwardDelta(_ d: Point) -> Double {
        switch layout.edge { case .left: return -d.x; case .right: return d.x; case .top: return -d.y; case .bottom: return d.y }
    }
    private func commitEnter(at p:Point,target:Point,delta d:Point,flags:CGEventFlags) -> Bool {
        let epoch = owner.enter(now:now); entryFlags = flags; pending.removeAll(); pendingTrackpad.removeAll()
        syncTrackpadMode(); syncWatchdog()
        HandoffTrace.write("enter epoch=\(epoch) mac=\(p) target=\(target)")
        let r = macScreen.bounds
        entryPoint = Point(min(r.maxX-3,max(r.x+3,p.x)),min(r.maxY-3,max(r.y+3,p.y)))
        transition.sent()
        let params = tabletEdgeParams(tabletPos: target, delta: d)
        capture.acquire(screen:macScreen) { [weak self] acquired in
            guard let self, self.owner.state == .entering, self.owner.epoch == epoch else { return }
            guard acquired else { self.returnToMac(reason:"Mac 입력을 전용으로 제어하지 못해 전환을 취소했습니다"); return }
            self.transport.setInteractive(true)
            var payload: [String: Any] = ["type":"enter","epoch":epoch,"x":target.x,"y":target.y]
            if self.tabletOverlay {
                payload["edge"] = params.edge
                payload["position"] = params.position
                payload["tilt"] = params.tilt
            }
            self.transport.send(payload)
        }
        onUpdate?(); return true
    }
    private func tabletEdgeParams(tabletPos:Point,delta:Point) -> (edge:String,position:Double,tilt:Double) {
        let clamp = { (v:Double) in min(0.85, max(-0.85, v)) }
        switch layout.edge {
        case .left:
            return ("right", tabletPos.y/tabletHeight, clamp(delta.y/max(1.0, abs(delta.x))))
        case .right:
            return ("left", tabletPos.y/tabletHeight, clamp(delta.y/max(1.0, abs(delta.x))))
        case .top:
            return ("bottom", tabletPos.x/tabletWidth, clamp(delta.x/max(1.0, abs(delta.y))))
        case .bottom:
            return ("top", tabletPos.x/tabletWidth, clamp(delta.x/max(1.0, abs(delta.y))))
        }
    }
    private func previewEdge(at point:Point,target:Point,progress:Double,delta:Point) {
        transition.sending(screen:macScreen,edge:layout.edge,point:point,progress:progress,direction:delta)
        guard tabletOverlay, (progress >= 1 || now-lastPreviewAt >= 0.016) else { return }
        lastPreviewAt = now
        let p = tabletEdgeParams(tabletPos: target, delta: delta)
        transport.send(["type":"transition","phase":"peek","edge":p.edge,"position":p.position,"progress":progress,"tilt":p.tilt])
    }
    private func handleTrackpadFrame(_ frame: TrackpadManager.Frame) {
        guard enabled, ready else { return }
        if owner.state == .local {
            guard !tabletLocked, validLayout, !frame.button, buttons == 0, localKeys.isEmpty,
                  let delta = frame.singleFingerDelta,
                  let cgPos = CGEvent(source: nil)?.location else { return }
            let p = Point(cgPos.x, cgPos.y)
            guard let target = layout.boundaryPoint(at: p, mac: macScreen.bounds, width: tabletWidth, height: tabletHeight, margin: 2.5) else { return }
            let outward = outwardDelta(delta)
            guard outward > 0.1 else { return }
            let wasIdle = edgePush.lastContact == 0
            let commit = edgePush.pushSmooth(outward: outward, atBoundary: true, now: now)
            if wasIdle && edgePush.lastContact > 0 { syncTrackpadMode(); syncWatchdog() }
            previewEdge(at: p, target: target, progress: edgePush.progress, delta: delta)
            if commit { _ = commitEnter(at: p, target: target, delta: delta, flags: CGEvent(source: nil)?.flags ?? []) }
            return
        }
        if owner.state == .entering {
            if pendingTrackpad.count >= 32 { pendingTrackpad.removeFirst() }
            pendingTrackpad.append(frame)
            return
        }
        guard owner.state == .remote else { return }
        if !frame.button, buttons == 0, keyboard.keys.isEmpty, now - lastCursorAt < 0.45,
           let delta = frame.singleFingerDelta,
           let p = layout.exit(at:tabletPoint,delta:delta,mac:macScreen.bounds,width:tabletWidth,height:tabletHeight) {
            returnToMac(reason:"Mac 조작 중 · 화면 끝에서 갤탭으로 이동",point:p,exitDelta:delta); return
        }
        sendInput(["type":"touchpad","c":frame.contacts,"t":frame.scanTime100Us,"b":frame.button ? 1 : 0])
    }
    private func handleRemote(_ type:CGEventType,_ e:CGEvent) {
        switch type {
        case .mouseMoved,.leftMouseDragged,.rightMouseDragged,.otherMouseDragged:
            if trackpad.isActive(now: now) { return }
            let delta = Point(e.getDoubleValueField(.mouseEventDeltaX),e.getDoubleValueField(.mouseEventDeltaY))
            if HandoffTrace.enabled && now-lastMotionTrace > 0.1 {
                lastMotionTrace = now
                HandoffTrace.write("remote event=\(e.location) delta=\(delta) native=\(tabletPoint) age=\(now-lastCursorAt) seq=\(owner.sequence) focus=\(NSApp.isActive)")
            }
            if !trackpad.physicalButton && buttons == 0 && keyboard.keys.isEmpty && now-lastCursorAt < 0.45,
               let p = layout.exit(at:tabletPoint,delta:delta,mac:macScreen.bounds,width:tabletWidth,height:tabletHeight) {
                returnToMac(reason:"Mac 조작 중 · 화면 끝에서 갤탭으로 이동",point:p,exitDelta:delta); return
            }
            fractionX += delta.x * pointerSpeed; fractionY += delta.y * pointerSpeed
            let dx = Int(fractionX.rounded()), dy = Int(fractionY.rounded()); fractionX -= Double(dx); fractionY -= Double(dy)
            if dx != 0 || dy != 0 { sendInput(["type":"pointer","dx":max(-32767,min(32767,dx)),"dy":max(-32767,min(32767,dy)),"buttons":buttons]) }
        case .leftMouseDown,.rightMouseDown,.otherMouseDown,.leftMouseUp,.rightMouseUp,.otherMouseUp:
            let down = type == .leftMouseDown || type == .rightMouseDown || type == .otherMouseDown
            if down, (type == .leftMouseDown || type == .rightMouseDown), trackpad.isActive(now: now) {
                trackpad.pushButtonState(true); return
            }
            if !down, (type == .leftMouseUp || type == .rightMouseUp), trackpad.physicalButton {
                trackpad.pushButtonState(false); return
            }
            let bit = 1 << min(4,max(0,Int(e.getIntegerValueField(.mouseEventButtonNumber))))
            if down { buttons |= bit } else { buttons &= ~bit }
            sendInput(["type":"pointer","dx":0,"dy":0,"buttons":buttons])
        case .scrollWheel:
            let continuous = e.getIntegerValueField(.scrollWheelEventIsContinuous) != 0
            let phase = e.getIntegerValueField(.scrollWheelEventScrollPhase)
            let momentum = e.getIntegerValueField(.scrollWheelEventMomentumPhase)
            if continuous && (trackpad.isActive(now: now) || phase != 0 || momentum != 0) { return }
            let x = e.getDoubleValueField(continuous ? .scrollWheelEventPointDeltaAxis2 : .scrollWheelEventDeltaAxis2)
            let y = e.getDoubleValueField(continuous ? .scrollWheelEventPointDeltaAxis1 : .scrollWheelEventDeltaAxis1)
            let gain = scrollSpeed * (reverseScroll ? -1.0 : 1.0) / (continuous ? 24.0 : 1.0)
            sendInput(["type":"scroll","x":max(-127,min(127,x*gain)),"y":max(-127,min(127,y*gain))])
        case .keyDown,.keyUp:
            let key = UInt16(e.getIntegerValueField(.keyboardEventKeycode))
            guard let usage = KeyMap.usage[key] else { return }
            keyboard.modifiers = modifiers(e.flags,tab:key == 48)
            keyboard.key(usage,down:type == .keyDown); sendKeyboard()
        case .flagsChanged:
            keyboard.modifiers = modifiers(e.flags)
            let newCapsLock = e.flags.contains(.maskAlphaShift)
            if e.getIntegerValueField(.keyboardEventKeycode) == 57 && newCapsLock != capsLock {
                let usage:UInt8 = capsAsLanguage ? 0x90 : 0x39
                keyboard.key(usage,down:true); sendKeyboard(); keyboard.key(usage,down:false)
            }
            capsLock = newCapsLock
            sendKeyboard()
        default: break
        }
    }
    private func modifiers(_ flags:CGEventFlags,tab:Bool = false) -> UInt8 {
        var m:UInt8 = 0
        if flags.contains(.maskControl) { m |= 1 }; if flags.contains(.maskShift) { m |= 2 }
        if flags.contains(.maskAlternate) { m |= 4 }
        if flags.contains(.maskCommand) { m |= commandAsControl ? (tab ? 4 : 1) : 8 }
        return m
    }
    private func sendKeyboard() { sendInput(["type":"keyboard","report":keyboard.report.map(Int.init)]) }
    private func sendInput(_ message:[String:Any]) {
        guard owner.state == .remote else { return }
        var m = message; m["epoch"] = owner.epoch; m["seq"] = owner.nextSequence(); transport.send(m)
    }
}
