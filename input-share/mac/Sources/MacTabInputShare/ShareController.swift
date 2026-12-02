import AppKit
import ApplicationServices
import InputShareCore
import os

struct MacScreen {
    let id: CGDirectDisplayID
    let bounds: Rect
    let name: String
    var widthMM: Double = 0
    var heightMM: Double = 0
    var builtin: Bool? = nil
    var isBuiltIn: Bool { builtin ?? (CGDisplayIsBuiltin(id) != 0) }
}

struct RemoteMonitor: Equatable {
    let id: String
    let name: String
    let x: Double
    let y: Double
    let width: Double
    let height: Double
    let dpi: Double
    let isPrimary: Bool
    var devicePath = ""
    var model = ""
    var widthMM: Double = 0
    var heightMM: Double = 0
}

/// The host integration surface is start/stop plus status/settings; no existing MacTab types.
final class ShareController {
    var onUpdate: (() -> Void)?
    private(set) var status = DesktopBuild.standalone ? "Windows PC를 선택하고 연결하세요" : "갤럭시탭을 선택하고 연결하세요"
    private(set) var enabled = false
    private(set) var ready = false
    private(set) var tabletLocked = false
    private(set) var lastDiscoveredCount: Int?
    private(set) var lastFailureKind: String?
    private(set) var tabletWidth: Double = 2960, tabletHeight: Double = 1848
    private(set) var tabletPoint = Point(0, 0)
    private(set) var remoteMonitors: [RemoteMonitor] = []
    private(set) var remoteMonitorTiles: [(monitor: RemoteMonitor, rect: Rect)] = []
    var freeArrangement = FreeArrangement()
    private var savedArrangeOrigins: [String: Point] = [:]
    private var savedArrangeOriginsByProfile: [String: [String: Point]] = [:]
    private var savedHiddenMonitorIDsByProfile: [String: [String]] = [:]
    private(set) var hiddenRemoteMonitorIDs: Set<String> = []
    private var lastRemoteMacScreenID: UInt32?
    var usingFreeArrangement: Bool { selectedPeer != nil && !remoteMonitors.isEmpty }
    var isClamshellMode: Bool { !cachedScreens.isEmpty && !cachedScreens.contains { CGDisplayIsBuiltin($0.id) != 0 } }
    var visibleRemoteMonitors: [RemoteMonitor] {
        let vis = remoteMonitors.filter { !hiddenRemoteMonitorIDs.contains($0.id) }
        return vis.isEmpty ? remoteMonitors : vis
    }
    var selectedMonitorID: String? {
        didSet {
            settings.set(selectedMonitorID, forKey: "selectedMonitorID")
            rebuildDisplayCache()
            syncRemoteConfig()
            onUpdate?()
        }
    }
    var activeTargetMonitor: RemoteMonitor? {
        let mons = visibleRemoteMonitors
        guard selectedPeer != nil, !mons.isEmpty else { return nil }
        return mons.first { $0.id == selectedMonitorID }
            ?? mons.first(where: \.isPrimary)
            ?? mons.first
    }
    var targetWidth: Double { activeTargetMonitor?.width ?? tabletWidth }
    var targetHeight: Double { activeTargetMonitor?.height ?? tabletHeight }
    var selectedDevice: TabletDevice?
    var selectedDirectTablet: DirectTabletTarget?
    var selectedPeer: NetworkPeer?
    let settings: UserDefaults
    let isPreview: Bool
    private var incomingControl = IncomingControl()
    private var outgoingShortcuts = DesktopShortcutMapping()
    private let workspaceDisplays = MacWorkspaceDisplays()
    private(set) var desktopProfile: DesktopProfile = .laptop
    private(set) var applyingProfile = false
    var switchMonitorInput = false
    var followMonitorInput = false
    private var desktopRequestID: UInt64 = 0
    private var pendingDesktopProfile: DesktopProfile?
    private var nextDisplayProbe = 0.0
    private var desktopConfigured = false
    private var peerDisplayInputs = Set<UInt32>()
    private(set) var desktopIssue: String?
    var macInputSource: UInt32 { settings.integer(forKey:"macInputSource") == 0x12 ? 0x12 : 0x11 }
    var hasConfiguredDesktop: Bool { desktopConfigured }
    var desktopInputReady: Bool { ready && desktopIssue == nil && hasPermission && (tap != nil || isPreview) && desktopConfigured && !applyingProfile && sharingEnabled && (desktopProfile != .external || remoteMonitors.count == 1) }
    var desktopSummary: String {
        if !ready && lastFailureKind != nil { return status }
        if !enabled { return "아직 연결하지 않았습니다" }
        if !ready { return "Windows PC에 연결 중입니다" }
        if !hasPermission { return "Mac 입력 제어 권한이 필요합니다" }
        if tap == nil && !isPreview { return "Mac 입력 수집을 시작하지 못했습니다" }
        if applyingProfile { return "화면 구성을 전환하고 있습니다…" }
        if let issue = desktopIssue { return issue }
        if !desktopConfigured { return "PC 연결 완료 · 화면 사용 방식을 고르고 아래 버튼을 누르세요" }
        if !desktopProfile.sharesInput { return "각자 사용 중 · 기기 사이로 입력을 넘기지 않습니다" }
        if desktopProfile == .external && remoteMonitors.count != 1 { return "Windows에 Dell 화면이 남아 있습니다 · 화면 구성을 다시 적용하세요" }
        if !sharingEnabled { return "맥북 화면을 열거나 Dell을 Mac에서 사용하는 구성을 선택하세요" }
        return desktopProfile == .external ? "공유 중 · LG 오른쪽 ↔ Dell 왼쪽으로 커서를 이동하세요" : "공유 중 · Windows Dell 아래 ↔ 맥북 위로 커서를 이동하세요"
    }
    func setMacInput(_ input: UInt32) {
        guard input == 0x11 || input == 0x12 else { return }
        settings.set(Int(input),forKey:"macInputSource"); nextDisplayProbe = 0; onUpdate?()
    }
    private var resumingDesktop = false
    var sharingEnabled: Bool {
        selectedPeer == nil || ((!DesktopBuild.standalone || desktopConfigured)
            && desktopProfile.sharesInput && (desktopProfile != .laptop || workspaceDisplays.hasBuiltin))
    }
    var layout = Layout() { didSet { rebuildDisplayCache(); save(); onUpdate?() } }
    var pointerSpeed = 0.4 { didSet { save() } }
    var scrollSpeed = 1.0 { didSet { save() } }
    var reverseScroll = false { didSet { save() } }
    var commandAsControl = true { didSet { save() } }
    var capsAsLanguage = true { didSet { save() } }
    var autoConnect = true { didSet { save(); syncWatchdog(); onUpdate?() } }
    var autoReconnect = true { didSet { save() } }
    var hasPermission: Bool { isPreview || AXIsProcessTrusted() }
    var hasTrackpadPermission: Bool { TrackpadManager.hasListenPermission }
    var isRemote: Bool { owner.state == .remote }
    var isEntering: Bool { owner.state == .entering }
    private let transport = ADBTransport()
    private let directTablet = DirectTabletTransport()
    private let netTransport = NetworkTransport()
    private var connectingTransport: String?
    private(set) var activeTransport: String?
    private(set) var activeDeviceLabel: String?
    private(set) var transportReason: String?
    private var nextRecoveryCheck = 0.0
    private var directDeadline: Double?
    private var preferredTabletModel: String?
    private var pendingDirect: DirectTabletTarget?
    var tabletFingerprint: String? { settings.string(forKey: "lastDirectTabletFingerprint") }
    var allowDirectRecovery: Bool {
        !DesktopBuild.standalone && !manualStop && selectedPeer == nil && activeTransport != "direct" &&
            connectingTransport != "direct" && (enabled || autoConnect) && owner.state == .local
    }
    private var safeToSwitchTablet: Bool {
        owner.state == .local && !macInjector.active && localKeys.isEmpty && NSEvent.pressedMouseButtons == 0 &&
            CGEventSource.flagsState(.combinedSessionState).intersection([.maskShift,.maskControl,.maskAlternate,.maskCommand]).isEmpty
    }
    let exchange = ExchangeBroker()
    var sharesClipboard = true {
        didSet { settings.set(sharesClipboard,forKey:"sharesClipboard"); syncExchange(); onUpdate?() }
    }
    private func syncExchange() {
        guard DesktopBuild.standalone, !isPreview else { return }
        exchange.setEnabled(ready && sharingEnabled && sharesClipboard)
    }
    private var macInjector = MacInputInjector()
    private var macInjectorReturnEdge: Edge?
    private var remoteDeviceName: String?

    static func isValidNetworkPeer(_ peer: NetworkPeer) -> Bool {
        switch peer.endpoint {
        case .bonjour:
            return true
        case .hostPort(let host, _):
            let trimmed = host.trimmingCharacters(in: .whitespacesAndNewlines)
            return !trimmed.isEmpty && !trimmed.allSatisfy(\.isNumber)
        }
    }
    var isWindowsTarget: Bool { selectedPeer != nil }
    var targetDisplayName: String {
        if DesktopBuild.standalone || selectedPeer != nil { return remoteDeviceName ?? selectedPeer?.name ?? "Windows PC" }
        return "Galaxy Tab"
    }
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
    private let shareLog = Logger(subsystem: "com.androidmac.mactab.inputshare", category: "Share")
    private var edgePush = EdgePush()
    private var returnEdgePush = EdgePush()
    private var remoteEnteredAt = 0.0
    private var warpMotion = WarpMotion()
    private var entryPoint: Point?
    private var buttons = 0
    private var lastRemoteButtonReleaseAt = 0.0
    private var localKeys = Set<UInt16>()
    private let motionTypes: Set<CGEventType> = [.mouseMoved, .leftMouseDragged, .rightMouseDragged, .otherMouseDragged]
    private var pending: [(CGEventType, CGEvent)] = []
    private var entryTrackpadFrame: TrackpadManager.Frame?
    private var entryFlags: CGEventFlags = []
    private var capsLock = false
    private var fractionX = 0.0, fractionY = 0.0
    private var lastReceive = 0.0
    private var cursorSequence: UInt64 = 0
    private var lastInwardSequence: UInt64 = 0
    private var canUseExitPosition: Bool {
        now - lastCursorAt < 0.45 && (selectedPeer != nil || cursorSequence >= lastInwardSequence)
    }
    private var lastCursorAt = 0.0
    private var lastMotionTrace = 0.0
    private var nextTimingSample = 0.0
    private var timingSample: (sequence: UInt64, sent: Double)?
    private var tabletOverlay = false
    private var lastPreviewAt = 0.0
    private var directConnectedAt = 0.0
    private var directFailStreak = 0
    private var stableDeviceID: String?
    private var reconnectAttempt = 0
    private var retryGeneration = 0
    private var manualStop = false
    /// Peers whose authentication the user stopped (cancelled, wrong key). Automatic connection skips them
    /// until the deadline or until the user connects to them directly; keyed by "id:" and "name:".
    private var authSuppressedUntil: [String: Date] = [:]
    private static let authSuppression: TimeInterval = 12 * 60 * 60
    private var autoProbeInFlight = false
    private var lastAutoProbeAt = 0.0
    private var autoProbeInterval = 2.0
    private var observations: [NSObjectProtocol] = []
    private var now: Double { ProcessInfo.processInfo.systemUptime }

    init(preview: Bool = false, desktopConfiguredPreview: Bool = true) {
        isPreview = preview
        settings = UserDefaults(suiteName: preview ? "\(DesktopBuild.settingsDomain).preview" : DesktopBuild.settingsDomain)!
        if preview {
            let book = MacScreen(id: 1001, bounds: Rect(204,1080,1512,982), name: "MacBook Pro", widthMM: 302,heightMM:196,builtin:true)
            let dell = MacScreen(id: 1002,bounds:Rect(0,0,1920,1080),name:"AW2525HM",widthMM:543,heightMM:302,builtin:false)
            let lg = RemoteMonitor(id:"LG",name:"LG 27GP850",x:0,y:0,width:2560,height:1440,dpi:96,isPrimary:true,model:"27GP850",widthMM:598,heightMM:336)
            cachedScreens = [dell,book]; cachedMacScreen = dell; cachedValidLayout = true
            remoteMonitors = [lg]; desktopProfile = .external; desktopConfigured = desktopConfiguredPreview
            selectedPeer = NetworkPeer(id:"preview",name:"Windows 데스크톱",endpoint:.hostPort(host:"192.168.1.10",port:49200))
            freeArrangement = .desktop(macScreens:cachedScreens,winMonitors:remoteMonitors,profile:.external)
            remoteMonitorTiles = freeArrangement.nodes.compactMap { node in node.winMonitor.map { ($0,node.rect) } }
            enabled = true;ready = true;autoConnect = false
            status = "Dell + 맥북 사용 중 · 화면 끝에서 양방향 전환"
            return
        }
        if DesktopBuild.standalone {
            pointerSpeed = 1
            desktopProfile = DesktopProfile(rawValue: settings.string(forKey: "desktopProfile") ?? "") ?? .laptop
            switchMonitorInput = settings.bool(forKey: "switchMonitorInput")
            followMonitorInput = settings.bool(forKey: "followMonitorInput")
            autoConnect = settings.bool(forKey: "autoConnect")
        }
        if let data = settings.data(forKey: "layout"), let stored = try? JSONDecoder().decode(Layout.self, from: data) { layout = stored }
        if settings.object(forKey: "pointerSpeed") != nil { pointerSpeed = settings.double(forKey: "pointerSpeed") }
        if settings.object(forKey: "scrollSpeed") != nil { scrollSpeed = settings.double(forKey: "scrollSpeed") }
        if settings.object(forKey: "commandAsControl") != nil { commandAsControl = settings.bool(forKey: "commandAsControl") }
        if settings.object(forKey: "capsAsLanguage") != nil { capsAsLanguage = settings.bool(forKey: "capsAsLanguage") }
        if settings.object(forKey: "autoConnect") != nil { autoConnect = settings.bool(forKey: "autoConnect") }
        if settings.object(forKey: "autoReconnect") != nil { autoReconnect = settings.bool(forKey: "autoReconnect") }
        selectedMonitorID = settings.string(forKey: "selectedMonitorID")
        if let rawOrigins = settings.dictionary(forKey: "freeArrangeOrigins") as? [String: [Double]] {
            for (k, v) in rawOrigins where v.count == 2 {
                savedArrangeOrigins[k] = Point(v[0], v[1])
            }
        }
        if let rawProfiles = settings.dictionary(forKey: "freeArrangeOriginsByProfile") as? [String: [String: [Double]]] {
            for (profile, map) in rawProfiles {
                var parsed: [String: Point] = [:]
                for (k, v) in map where v.count == 2 {
                    parsed[k] = Point(v[0], v[1])
                }
                if !parsed.isEmpty {
                    savedArrangeOriginsByProfile[profile] = parsed
                }
            }
        }
        if let rawHidden = settings.dictionary(forKey: "hiddenRemoteMonitorIDsByProfile") as? [String: [String]] {
            savedHiddenMonitorIDsByProfile = rawHidden
        }
        if let peerData = settings.data(forKey: "lastNetworkPeer"),
           let storedPeer = try? JSONDecoder().decode(NetworkPeer.self, from: peerData),
           settings.string(forKey: "lastTargetKind") != "android" {
            if Self.isValidNetworkPeer(storedPeer) {
                selectedPeer = storedPeer
            } else {
                settings.removeObject(forKey: "lastNetworkPeer")
            }
        }
        reverseScroll = settings.bool(forKey: "reverseScroll")
        transport.onMessage = { [weak self] message in
            guard let self, self.connectingTransport == "adb" else { return }
            self.receive(message)
        }
        transport.onStatus = { [weak self] text in
            guard let self, self.connectingTransport == "adb" else { return }
            self.setStatus(text)
        }
        transport.onFailure = { [weak self] text in
            guard let self, self.connectingTransport == "adb" else { return }
            self.failed(text)
        }
        directTablet.onMessage = { [weak self] message in
            guard let self, self.connectingTransport == "direct" else { return }
            self.receive(message)
        }
        directTablet.onStatus = { [weak self] text in
            guard let self, self.connectingTransport == "direct" else { return }
            self.setStatus(text)
        }
        directTablet.onFailure = { [weak self] text in
            guard let self, self.connectingTransport == "direct" else { return }
            self.failed(text)
        }
        netTransport.onMessage = { [weak self] message in
            guard let self, self.connectingTransport == "windows" else { return }
            self.receive(message)
        }
        netTransport.onStatus = { [weak self] text in
            guard let self, self.connectingTransport == "windows" else { return }
            self.setStatus(text)
        }
        netTransport.onFailure = { [weak self] text in
            guard let self, self.connectingTransport == "windows" else { return }
            self.failed(text)
        }
        if settings.object(forKey:"sharesClipboard") != nil { sharesClipboard = settings.bool(forKey:"sharesClipboard") }
        exchange.onUpdate = { [weak self] in self?.onUpdate?() }
        netTransport.onExchangeSession = { [weak self] hello, endpoint, fingerprint in
            guard let self else { return }
            self.exchange.start(hello:hello,endpoint:endpoint,fingerprint:fingerprint,enabled:self.ready && self.sharingEnabled && self.sharesClipboard)
        }
        // Only the Windows helper connects to discovered peers on its own. MacTab starts peer discovery
        // when its settings window is shown, so idle launches never scan the LAN or browse Bonjour.
        if DesktopBuild.standalone {
            _ = NetworkTransport.startDiscovery { [weak self] peers in
                self?.autoConnectPeersIfDiscovered(peers)
            }
        }
        capture.onWarp = { [weak self] from, to in
            guard let self else { return }
            self.warpMotion.record(from: from, to: to, now: self.now)
            HandoffTrace.write("warp from=\(from) to=\(to)")
        }
        macInjector.onWarp = { [weak self] from, to in
            guard let self else { return }
            self.warpMotion.record(from: from, to: to, now: self.now)
        }
        macInjector.preparePaste = { [weak self] in self?.exchange.preparePaste() ?? false }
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
            if let self, DesktopBuild.standalone, self.desktopConfigured, !self.applyingProfile {
                if self.desktopProfile == .external && !self.workspaceDisplays.hasExternal {
                    self.applyDesktopProfile(self.workspaceDisplays.hasBuiltin ? .laptop : .independent)
                } else if self.desktopProfile != .external { try? self.workspaceDisplays.apply(self.desktopProfile) }
            }
            self?.rebuildDisplayCache()
            self?.returnToMac(reason: "화면 구성이 바뀌어 Mac으로 돌아왔습니다")
            self?.syncRemoteConfig()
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

    private func arrangeProfileKey(macScreens: [MacScreen], winMonitors: [RemoteMonitor]) -> String {
        let shell = (!macScreens.isEmpty && !macScreens.contains { CGDisplayIsBuiltin($0.id) != 0 }) ? "clamshell" : "open"
        let peerKey = stableDeviceID ?? selectedPeer?.id ?? "win"
        let macDesc = macScreens
            .map {
                let kind = CGDisplayIsBuiltin($0.id) != 0 ? "builtin" : "ext"
                return "\(kind):\($0.name):\(Int($0.bounds.width))x\(Int($0.bounds.height))"
            }
            .sorted()
            .joined(separator: ",")
        let winDesc = winMonitors
            .sorted { $0.id < $1.id }
            .map { "\($0.id):\(Int($0.width))x\(Int($0.height))" }
            .joined(separator: ",")
        return "\(DesktopBuild.standalone ? desktopProfile.rawValue : "legacy")|\(shell)|\(peerKey)|mac[\(macDesc)]|win[\(winDesc)]"
    }

    private func profileOriginsFor(macScreens: [MacScreen], winMonitors: [RemoteMonitor]) -> [String: Point] {
        let key = arrangeProfileKey(macScreens: macScreens, winMonitors: winMonitors)
        if let stored = savedArrangeOriginsByProfile[key] {
            return stored
        }
        // Only migrate legacy origins when the Windows monitor set and primary Mac id match the saved entries.
        let winIDs = Set(winMonitors.map { "win:\($0.id)" })
        let savedWinIDs = Set(savedArrangeOrigins.keys.filter { $0.hasPrefix("win:") })
        let hasBuiltin = macScreens.contains { CGDisplayIsBuiltin($0.id) != 0 }
        if hasBuiltin && !winIDs.isEmpty && savedWinIDs == winIDs {
            return savedArrangeOrigins
        }
        return [:]
    }

    private func rebuildDisplayCache() {
        let currentScreens: [MacScreen] = NSScreen.screens.compactMap { screen in
            guard let id = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? UInt32 else { return nil }
            guard CGDisplayMirrorsDisplay(id) == kCGNullDirectDisplay else { return nil }
            let r = CGDisplayBounds(id)
            let mm = CGDisplayScreenSize(id)
            return MacScreen(id: id, bounds: Rect(r.minX, r.minY, r.width, r.height), name: screen.localizedName, widthMM: mm.width, heightMM: mm.height)
        }
        cachedScreens = currentScreens
        cachedMacScreen = currentScreens.first(where: { $0.id == layout.displayID })
            ?? currentScreens.first(where: { $0.id == CGMainDisplayID() })
            ?? MacScreen(id: 0, bounds: Rect(0, 0, 1440, 900), name: "Mac")
        let t = layout.tabletRect(mac: cachedMacScreen.bounds, width: targetWidth, height: targetHeight)
        cachedTabletRect = t
        if selectedPeer != nil, !remoteMonitors.isEmpty {
            let key = arrangeProfileKey(macScreens: currentScreens, winMonitors: remoteMonitors)
            let validIDs = Set(remoteMonitors.map(\.id))
            var nextHidden = DesktopBuild.standalone ? Set<String>() : Set((savedHiddenMonitorIDsByProfile[key] ?? []).filter { validIDs.contains($0) })
            if nextHidden.count >= remoteMonitors.count {
                if let keep = remoteMonitors.first(where: \.isPrimary)?.id ?? remoteMonitors.first?.id {
                    nextHidden.remove(keep)
                }
            }
            hiddenRemoteMonitorIDs = nextHidden
            let activeWinMonitors = remoteMonitors.filter { !nextHidden.contains($0.id) }
            let finalWinMonitors = activeWinMonitors.isEmpty ? remoteMonitors : activeWinMonitors
            let activeOrigins = profileOriginsFor(macScreens: currentScreens, winMonitors: remoteMonitors)
            freeArrangement = FreeArrangement.build(
                macScreens: currentScreens,
                primaryMacID: cachedMacScreen.id,
                winMonitors: finalWinMonitors,
                savedOrigins: activeOrigins,
                defaultLayout: layout
            )
            if DesktopBuild.standalone {
                freeArrangement = FreeArrangement.desktop(macScreens: currentScreens, winMonitors: finalWinMonitors, profile: desktopProfile)
            }
            remoteMonitorTiles = freeArrangement.nodes.compactMap { node in
                guard !node.isMac, let m = node.winMonitor else { return nil }
                return (m, node.rect)
            }
            cachedValidLayout = true
        } else {
            hiddenRemoteMonitorIDs = []
            freeArrangement = FreeArrangement()
            remoteMonitorTiles = []
            cachedValidLayout = !currentScreens.contains { s in
                let r = s.bounds
                return min(t.maxX, r.maxX) - max(t.x, r.x) > 1 && min(t.maxY, r.maxY) - max(t.y, r.y) > 1
            }
        }
        if let p = CGEvent(source: nil)?.location {
            updatePointerProximity(Point(p.x, p.y))
        }
    }

    func moveArrangeNode(at index: Int, to proposed: Point, snapDistance: Double) {
        freeArrangement.moveNode(at: index, to: proposed, snapDistance: snapDistance)
    }

    func finishArrangeDrag(at index: Int) {
        freeArrangement.resolveOverlap(at: index)
        persistFreeOrigins()
        syncRemoteConfig()
        onUpdate?()
    }

    func setRemoteMonitorHidden(_ monitorID: String, hidden: Bool) {
        guard !remoteMonitors.isEmpty else { return }
        var next = hiddenRemoteMonitorIDs
        if hidden {
            let remaining = remoteMonitors.filter { $0.id != monitorID && !next.contains($0.id) }
            guard !remaining.isEmpty else { return }
            next.insert(monitorID)
        } else {
            next.remove(monitorID)
        }
        returnToMac()
        let key = arrangeProfileKey(macScreens: cachedScreens, winMonitors: remoteMonitors)
        hiddenRemoteMonitorIDs = next
        if next.isEmpty {
            savedHiddenMonitorIDsByProfile.removeValue(forKey: key)
        } else {
            savedHiddenMonitorIDsByProfile[key] = Array(next).sorted()
        }
        settings.set(savedHiddenMonitorIDsByProfile, forKey: "hiddenRemoteMonitorIDsByProfile")
        rebuildDisplayCache()
        syncRemoteConfig()
        onUpdate?()
    }

    func resetFreeArrangement() {
        returnToMac()
        let key = arrangeProfileKey(macScreens: cachedScreens, winMonitors: remoteMonitors)
        savedArrangeOriginsByProfile.removeValue(forKey: key)
        persistProfilesToSettings()
        if isClamshellMode == false {
            savedArrangeOrigins.removeAll()
            settings.removeObject(forKey: "freeArrangeOrigins")
        }
        rebuildDisplayCache()
        syncRemoteConfig()
        onUpdate?()
    }

    func applyQuickEdge(_ edge: Edge) {
        returnToMac()
        var l = layout; l.edge = edge; l.offset = 0; layout = l
        if usingFreeArrangement {
            let key = arrangeProfileKey(macScreens: cachedScreens, winMonitors: remoteMonitors)
            savedArrangeOriginsByProfile.removeValue(forKey: key)
            persistProfilesToSettings()
            if isClamshellMode == false {
                savedArrangeOrigins.removeAll()
                settings.removeObject(forKey: "freeArrangeOrigins")
            }
            rebuildDisplayCache()
            syncRemoteConfig()
        }
        onUpdate?()
    }

    private func persistProfilesToSettings() {
        var encoded: [String: [String: [Double]]] = [:]
        for (profile, origins) in savedArrangeOriginsByProfile {
            var dict: [String: [Double]] = [:]
            for (k, p) in origins {
                dict[k] = [p.x, p.y]
            }
            encoded[profile] = dict
        }
        settings.set(encoded, forKey: "freeArrangeOriginsByProfile")
    }

    private func persistFreeOrigins() {
        let key = arrangeProfileKey(macScreens: cachedScreens, winMonitors: remoteMonitors)
        var originsMap: [String: Point] = savedArrangeOriginsByProfile[key] ?? [:]
        var dict: [String: [Double]] = [:]
        for node in freeArrangement.nodes {
            let p = Point(node.rect.x, node.rect.y)
            originsMap[node.id] = p
            savedArrangeOrigins[node.id] = p
            dict[node.id] = [p.x, p.y]
            if node.isMac && node.macDisplayID == cachedMacScreen.id {
                originsMap["mac:primary"] = p
                dict["mac:primary"] = [p.x, p.y]
            }
        }
        savedArrangeOriginsByProfile[key] = originsMap
        persistProfilesToSettings()
        if !isClamshellMode {
            settings.set(dict, forKey: "freeArrangeOrigins")
        }
        remoteMonitorTiles = freeArrangement.nodes.compactMap { node in
            guard !node.isMac, let m = node.winMonitor else { return nil }
            return (m, node.rect)
        }
    }

    private func edgeDistance(point p: Point, bounds r: Rect) -> Double {
        if usingFreeArrangement {
            return min(abs(p.x - r.x), abs(r.maxX - p.x), abs(p.y - r.y), abs(r.maxY - p.y))
        }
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
        // Waiting for the tablet only polls the recovery handoff, itself throttled to 0.5s.
        if !ready { return 0.5 }
        if tap == nil { return 0.15 }
        if owner.state != .local || macInjector.active || capture.engaged || edgePush.lastContact > 0 { return 0.05 }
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

    private func sendTransport(_ message: [String: Any]) {
        if selectedPeer != nil {
            var payload = message
            if payload["source"] == nil { payload["source"] = "mac" }
            netTransport.send(payload)
        } else if selectedDirectTablet != nil {
            if let type = message["type"] as? String {
                if type == "enter", let ep = (message["epoch"] as? NSNumber)?.uint64Value {
                    directTablet.setActiveEpoch(ep)
                } else if type == "leave" {
                    directTablet.setActiveEpoch(0)
                }
            }
            directTablet.send(message)
        } else {
            transport.send(message)
        }
    }
    private func setTransportInteractive(_ on: Bool) {
        if selectedPeer != nil { netTransport.setInteractive(on) }
        else if selectedDirectTablet != nil { directTablet.setInteractive(on, epoch: on ? owner.epoch : 0) }
        else { transport.setInteractive(on) }
    }
    private func stopTransports() {
        exchange.stop()
        transport.stop()
        directTablet.stop()
        netTransport.stop()
    }

    private static func suppressionKeys(_ peer: NetworkPeer) -> [String] { ["id:\(peer.id)", "name:\(peer.name)"] }
    private func isAuthSuppressed(_ peer: NetworkPeer) -> Bool {
        let now = Date()
        authSuppressedUntil = authSuppressedUntil.filter { $0.value > now }
        return Self.suppressionKeys(peer).contains { authSuppressedUntil[$0] != nil }
    }
    private func suppressAuth(_ peer: NetworkPeer) {
        let until = Date().addingTimeInterval(Self.authSuppression)
        for key in Self.suppressionKeys(peer) { authSuppressedUntil[key] = until }
    }
    /// The user chose to connect: lift any automatic-connection pause for this peer.
    func start() {
        if let peer = selectedPeer { for key in Self.suppressionKeys(peer) { authSuppressedUntil[key] = nil } }
        if !DesktopBuild.standalone && selectedPeer == nil {
            connectPreferred(preferredModel: selectedDevice?.model ?? selectedDirectTablet?.model)
        } else { beginConnection() }
    }
    /// Discovery, wake and watchdog connections. Never reopens an authentication the user stopped.
    @discardableResult
    private func startAutomatically() -> Bool {
        if let peer = selectedPeer, isAuthSuppressed(peer) { return false }
        beginConnection()
        return true
    }
    private func beginConnection() {
        guard !isPreview else { return }
        guard selectedPeer != nil || selectedDirectTablet != nil || selectedDevice != nil else { setStatus("먼저 연결할 기기(Galaxy Tab 또는 Windows PC)를 선택하세요"); return }
        manualStop = false
        activeTransport = nil
        activeDeviceLabel = nil
        lastFailureKind = nil
        enabled = true; ready = false; tabletLocked = false; tabletOverlay = false; retryGeneration += 1; reconnectAttempt = 0
        stableDeviceID = nil; desktopConfigured = false; desktopIssue = nil; peerDisplayInputs = []
        incomingControl.reconnect()
        remoteMonitors = []
        remoteMonitorTiles = []
        remoteDeviceName = selectedPeer?.name ?? selectedDirectTablet?.model
        returnToMac()
        stopTransports()
        if let peer = selectedPeer {
            connectingTransport = "windows"
            settings.set(try? JSONEncoder().encode(peer), forKey: "lastNetworkPeer")
            settings.set("windows", forKey: "lastTargetKind")
            setStatus("\(peer.name)에 연결 중")
            netTransport.start(peer: peer)
        } else if let target = selectedDirectTablet {
            connectingTransport = "direct"
            settings.set("android", forKey: "lastTargetKind")
            setStatus("\(target.model)에 직접 TLS (Shizuku) 연결 중")
            directTablet.start(target: target)
        } else if let device = selectedDevice {
            connectingTransport = "adb"
            settings.set("android", forKey: "lastTargetKind")
            setStatus("갤탭에 연결 중 (ADB 폴백)")
            transport.start(device: device)
        }
        syncWatchdog()
    }
    func stop(manual: Bool = true) {
        guard !isPreview else { return }
        if let activeTransport {
            NSLog("Input Share transport stopped: %@ (%@)", activeTransport, manual ? "stop requested" : "system session inactive")
        }
        manualStop = manual
        autoProbeInterval = 2.0 // Look for the tablet promptly again after sleep or a session switch.
        pendingDirect = nil
        directDeadline = nil
        connectingTransport = nil
        activeTransport = nil
        activeDeviceLabel = nil
        transportReason = nil
        if !DesktopBuild.standalone { _ = DirectTabletTransport.consumeHandoff(recovery: true) }
        lastFailureKind = nil
        tabletOverlay = false
        enabled = false; ready = false; retryGeneration += 1
        returnToMac(); stopTransports(); removeTap(); setStatus("입력 공유가 중지됐습니다")
        syncWatchdog()
    }
    func noteDiscovered(_ devices: [TabletDevice]) {
        lastDiscoveredCount = devices.count
        onUpdate?()
    }
    /// MacTab asked for the Galaxy Tab (the tablet chose Input Share), so the target is the tablet even when
    /// the last session was with a Windows PC. Prefers a fresh short-lived Direct TLS handoff first, and
    /// falls back cleanly to ADB when Shizuku/direct TLS is unavailable.
    func connectPreferred(preferredModel: String? = nil, preferDirectHandoff: Bool = false) {
        manualStop = false
        if let handoff = DirectTabletTransport.consumeHandoff() {
            if activeTransport == "direct", selectedDirectTablet?.fingerprint == handoff.fingerprint { return }
            if ready && !safeToSwitchTablet {
                pendingDirect = handoff
                return
            }
            startDirect(handoff)
            return
        }
        if enabled && ready && selectedPeer == nil { return }
        if selectedPeer != nil { stop(manual: false); selectedPeer = nil }
        preferredTabletModel = preferredModel
        waitForDirect(reason: preferDirectHandoff ? "갤탭 직접 연결 정보 갱신 중" : "Shizuku 직접 연결 확인 중")
    }

    private func startDirect(_ target: DirectTabletTarget) {
        pendingDirect = nil
        preferredTabletModel = target.model
        selectedPeer = nil
        selectedDevice = nil
        selectedDirectTablet = target
        lastDiscoveredCount = max(lastDiscoveredCount ?? 0, 1)
        beginConnection()
    }

    private func waitForDirect(reason: String) {
        if directDeadline == nil { directDeadline = now + 12 }
        enabled = true
        ready = false
        selectedDirectTablet = nil
        connectingTransport = nil
        retryGeneration += 1
        setStatus(reason)
        syncWatchdog()
    }

    private func checkDirectRecovery() {
        guard !DesktopBuild.standalone, !manualStop else { return }
        if activeTransport == "direct", ready, directFailStreak > 0, now - directConnectedAt >= 15.0 {
            directFailStreak = 0
        }
        guard now >= nextRecoveryCheck else { return }
        nextRecoveryCheck = now + 0.5
        if let pending = pendingDirect {
            if Date() >= pending.expiresAt { pendingDirect = nil }
            else if safeToSwitchTablet { startDirect(pending); return }
        }
        if allowDirectRecovery, safeToSwitchTablet, let target = DirectTabletTransport.consumeHandoff(recovery: true) {
            startDirect(target)
            return
        }
        if let deadline = directDeadline, now >= deadline, connectingTransport != "direct" {
            directDeadline = nil
            connectViaADBFallback()
        }
    }

    private func connectViaADBFallback() {
        selectedDirectTablet = nil
        connectingTransport = "adb"
        retryGeneration += 1
        let generation = retryGeneration
        if transportReason == nil { recordTransportReason("Shizuku 직접 연결 응답 시간 초과") }
        setStatus("직접 연결 대기 종료 · ADB 폴백으로 연결 중")
        if let id = stableDeviceID, !id.isEmpty, let target = selectedDevice {
            ADBTransport.resolve(target: target, deviceID: id) { [weak self] result in
                guard let self, self.enabled, self.retryGeneration == generation else { return }
                if case .success(let device?) = result {
                    self.selectedDevice = device
                    self.beginConnection()
                } else { self.fallbackUnavailable("이전에 연결한 갤탭의 ADB 연결을 기다리는 중") }
            }
            return
        }
        ADBTransport.devices { [weak self] result in
            guard let self, self.enabled, self.retryGeneration == generation else { return }
            switch result {
            case .failure(let error):
                self.fallbackUnavailable(error.localizedDescription)
            case .success(let list):
                self.lastDiscoveredCount = list.count
                let model = self.preferredTabletModel?.replacingOccurrences(of: "-", with: "_")
                let candidates = list.filter { device in model.map { device.model.caseInsensitiveCompare($0) == .orderedSame } ?? true }
                let current = candidates.first { $0.serial == self.selectedDevice?.serial }
                guard let device = current ?? candidates.first(where: { $0.model.hasPrefix("SM_X") }) ?? candidates.first else {
                    self.fallbackUnavailable("선택한 갤탭의 ADB 연결을 찾지 못했습니다")
                    return
                }
                self.selectedDevice = device
                self.selectedPeer = nil
                self.beginConnection()
            }
        }
    }

    private func fallbackUnavailable(_ message: String) {
        ready = false
        connectingTransport = nil
        lastFailureKind = "need_adb"
        enabled = autoReconnect
        directDeadline = enabled ? now + 15 : nil
        setStatus(message)
        syncWatchdog()
    }

    func autoConnectIfDiscovered(_ devices: [TabletDevice]) {
        lastDiscoveredCount = devices.count
        guard autoConnect, !enabled, !manualStop, !devices.isEmpty else { return }
        // The MacTab helper connects to a Windows PC only when the user picks it in the menu; on its own it
        // reaches only the Galaxy Tab.
        if DesktopBuild.standalone, settings.string(forKey: "lastTargetKind") == "windows" || selectedPeer != nil {
            let peers = NetworkTransport.currentPeers()
            if !peers.isEmpty {
                autoConnectPeersIfDiscovered(peers)
            } else if let peer = selectedPeer, Self.isValidNetworkPeer(peer) {
                startAutomatically()
            } else {
                NetworkTransport.probeLANPeers(force: true)
            }
            return
        }
        if selectedDevice == nil || !devices.contains(where: { $0.serial == selectedDevice?.serial }) {
            selectedDevice = devices.first(where: { $0.model.hasPrefix("SM_X") }) ?? devices[0]
        }
        selectedPeer = nil
        selectedDirectTablet = nil
        if DesktopBuild.standalone { startAutomatically() }
        else { connectPreferred(preferredModel: preferredTabletModel ?? selectedDevice?.model) }
    }
    func autoConnectPeersIfDiscovered(_ peers: [NetworkPeer]) {
        guard DesktopBuild.standalone else { return }
        guard autoConnect, !enabled, !manualStop else { return }
        let candidates = peers.filter { !isAuthSuppressed($0) }
        guard !candidates.isEmpty else { return }
        if settings.string(forKey: "lastTargetKind") == "android", (lastDiscoveredCount ?? 0) > 0 {
            return
        }
        let matched: NetworkPeer
        if let current = selectedPeer, let found = candidates.first(where: { $0.id == current.id || $0.name == current.name }) {
            matched = found
        } else {
            matched = candidates[0]
        }
        selectedDevice = nil
        selectedPeer = matched
        startAutomatically()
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
    func updateLayout(_ value: Layout) { returnToMac(); layout = value; syncRemoteConfig() }

    private func oppositeEdgeName(_ e: Edge) -> String {
        switch e {
        case .left: return "right"
        case .right: return "left"
        case .top: return "bottom"
        case .bottom: return "top"
        }
    }

    private func syncRemoteConfig() {
        syncExchange()
        guard enabled, ready, selectedPeer != nil else { return }
        var msg: [String: Any] = ["type": "config", "edge": oppositeEdgeName(layout.edge)]
        msg["sharingEnabled"] = sharingEnabled && !applyingProfile
        if let mon = activeTargetMonitor {
            msg["targetMonitor"] = mon.id
        }
        if usingFreeArrangement {
            msg["bridges"] = freeArrangement.bridges().map { $0.toPayload() }
            msg["ignoredMonitors"] = Array(hiddenRemoteMonitorIDs).sorted()
        }
        sendTransport(msg)
    }

    @discardableResult
    private func parseMonitors(from m: [String: Any]) -> Bool {
        guard let raw = m["monitors"] as? [[String: Any]] else { return false }
        let parsed: [RemoteMonitor] = raw.compactMap { item in
            guard let id = item["id"] as? String,
                  let w = (item["width"] as? NSNumber)?.doubleValue,
                  let h = (item["height"] as? NSNumber)?.doubleValue,
                  w > 6, h > 6 else { return nil }
            let name = (item["name"] as? String) ?? id
            let x = (item["x"] as? NSNumber)?.doubleValue ?? 0
            let y = (item["y"] as? NSNumber)?.doubleValue ?? 0
            let dpi = (item["dpi"] as? NSNumber)?.doubleValue ?? 96
            let primary = (item["primary"] as? Bool) ?? false
            return RemoteMonitor(id: id, name: name, x: x, y: y, width: w, height: h, dpi: dpi, isPrimary: primary,
                                 devicePath: item["devicePath"] as? String ?? "", model: item["model"] as? String ?? "",
                                 widthMM: (item["widthMM"] as? NSNumber)?.doubleValue ?? 0,
                                 heightMM: (item["heightMM"] as? NSNumber)?.doubleValue ?? 0)
        }
        guard !parsed.isEmpty, parsed != remoteMonitors else { return false }
        remoteMonitors = parsed
        if selectedMonitorID == nil || !parsed.contains(where: { $0.id == selectedMonitorID }) {
            selectedMonitorID = (parsed.first(where: \.isPrimary) ?? parsed.first)?.id
        } else {
            rebuildDisplayCache()
            syncRemoteConfig()
        }
        return true
    }
    func returnToMac(reason: String? = nil, point: Point? = nil, exitDelta: Point? = nil) {
        if point != nil { exchange.entering() }
        guard !isPreview else { return }
        if macInjector.active {
            let ep = macInjector.epoch
            macInjector.leave()
            sendTransport(["type": "leave", "source": "windows", "epoch": ep])
        }
        macInjectorReturnEdge = nil
        incomingControl.leave()
        let wasSharing = owner.state != .local
        let exitTabletPoint = tabletPoint
        if wasSharing {
            let reasonText = reason ?? "explicit"
            let exitKind = exitDelta != nil ? "edge" : "non-edge"
            shareLog.notice("returnToMac epoch=\(self.owner.epoch, privacy: .public) exit=\(exitKind, privacy: .public) reason=\(reasonText, privacy: .public)")
            HandoffTrace.write("return epoch=\(owner.epoch) from=\(owner.state) reason=\(reasonText) native=\(tabletPoint) seq=\(owner.sequence)")
        }
        let keepOverlay = wasSharing && enabled && exitDelta != nil && tabletOverlay
        if wasSharing {
            sendTransport(keepOverlay
                ? ["type": "leave", "epoch": owner.epoch, "keepOverlay": true]
                : ["type": "leave", "epoch": owner.epoch])
        }
        owner.leave(now: now); outgoingShortcuts.reset(); keyboard.release(); trackpad.resetRemoteState(); buttons = 0; pending.removeAll(); entryTrackpadFrame = nil; localKeys.removeAll()
        timingSample = nil
        fractionX = 0; fractionY = 0; setTransportInteractive(false)
        let restore = point ?? entryPoint ?? macScreen.bounds.center
        warpMotion.reset()
        capture.release(at:wasSharing ? restore : nil)
        if tabletOverlay {
            if wasSharing, enabled, let exitDelta {
                let p = tabletEdgeParams(tabletPos: exitTabletPoint, delta: exitDelta)
                sendTransport(["type":"transition","phase":"absorb","edge":p.edge,"position":p.position,"tilt":p.tilt])
            } else {
                sendTransport(["type":"transition","phase": enabled ? "cancel" : "hide"])
            }
        }
        edgePush.reset(); returnEdgePush.reset(); entryPoint = nil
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
    private func recordTransportReason(_ reason: String) {
        transportReason = reason
        NSLog("Input Share transport: %@", reason)
    }

    private func failed(_ text: String) {
        exchange.stop()
        guard enabled else { return }
        applyingProfile = false; pendingDesktopProfile = nil; resumingDesktop = false
        if DesktopBuild.standalone { desktopConfigured = false }
        let lower = text.lowercased()
        lastFailureKind = (lower.contains("무선 디버깅") || lower.contains("adb") || lower.contains("offline") || lower.contains("not found") || lower.contains("no device")) ? "need_adb" : "error"
        let authenticationStopped = text.contains("연결 키") || text.contains("연결 확인을 취소")
        if authenticationStopped {
            enabled = false; retryGeneration += 1
            if let peer = selectedPeer { suppressAuth(peer) }
        }
        activeTransport = nil
        activeDeviceLabel = nil
        let wasReady = ready
        ready = false; returnToMac(); removeTap(); syncWatchdog()
        if authenticationStopped {
            setStatus("\(text) · 자동 연결을 멈췄습니다. ‘연결’을 누르면 다시 시도합니다")
            return
        }
        if let direct = selectedDirectTablet {
            recordTransportReason(text)
            preferredTabletModel = direct.model
            directTablet.stop()
            selectedDirectTablet = nil
            connectingTransport = nil
            if !wasReady || (now - directConnectedAt < 15.0) {
                directFailStreak = min(4, directFailStreak + 1)
            }
            if wasReady && !autoReconnect {
                stop(manual: true)
                setStatus(text)
            } else if let deadline = directDeadline, now >= deadline {
                directDeadline = nil
                let backoff = min(120.0, 15.0 * pow(2.0, Double(max(0, directFailStreak - 1))))
                nextRecoveryCheck = now + backoff
                connectViaADBFallback()
            } else {
                let backoff = min(60.0, 4.0 * pow(2.0, Double(max(0, directFailStreak - 1))))
                nextRecoveryCheck = max(nextRecoveryCheck, now + backoff)
                waitForDirect(reason: "Shizuku 직접 연결 재시도 중 · " + text)
            }
            return
        }
        setStatus(text)
        guard autoReconnect else { return }
        if let peer = selectedPeer {
            reconnectAttempt += 1; retryGeneration += 1; let retry = retryGeneration
            let delay = min(15.0, pow(2, Double(min(4, reconnectAttempt - 1))))
            DispatchQueue.main.asyncAfter(deadline: .now() + delay) { [weak self] in
                guard let self, self.enabled, self.retryGeneration == retry, self.selectedPeer == peer else { return }
                self.setStatus("\(peer.name)에 다시 연결 중")
                self.netTransport.start(peer: peer)
            }
            return
        }
        guard let target = selectedDevice else { return }
        if !DesktopBuild.standalone {
            preferredTabletModel = target.model
            recordTransportReason(text)
            waitForDirect(reason: "Shizuku 직접 연결 재시도 중")
            return
        }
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
        if selectedPeer != nil {
            if ["pointer", "scroll", "keyboard"].contains(type) {
                guard m["source"] as? String == "windows",
                      incomingControl.input(epoch: (m["epoch"] as? NSNumber)?.uint64Value ?? 0,
                                            sequence: (m["seq"] as? NSNumber)?.uint64Value ?? 0) else { return }
            }
            if type == "displayProfile" { desktopProfileReply(m); return }
            if type == "displayProbe" { desktopProbeReply(m); return }
        }
        lastReceive = now; owner.heard(now: now)
        if let w = (m["width"] as? NSNumber)?.doubleValue, let h = (m["height"] as? NSNumber)?.doubleValue, w > 6, h > 6 {
            let changed = w != tabletWidth || h != tabletHeight
            if ready && changed {
                returnToMac(reason: selectedPeer != nil ? "상대 PC 화면 구성이 바뀌어 배치를 갱신했습니다" : "갤탭 회전에 맞춰 배치를 갱신했습니다")
            }
            tabletWidth = w; tabletHeight = h
            if changed { rebuildDisplayCache() }
        }
        if parseMonitors(from: m) {
            if ready && owner.state != .local {
                returnToMac(reason: "상대 PC 화면 구성이 바뀌어 배치를 갱신했습니다")
            }
            onUpdate?()
        }
        if let locked = m["locked"] as? Bool { tabletLocked = locked }
        let epoch = (m["epoch"] as? NSNumber)?.uint64Value ?? 0
        let sampleSequence = (m["lastSeq"] as? NSNumber)?.uint64Value ?? 0
        let currentSample = selectedPeer != nil || owner.state == .local ||
            (epoch == owner.epoch && sampleSequence >= cursorSequence)
        if currentSample, let x = (m["x"] as? NSNumber)?.doubleValue, let y = (m["y"] as? NSNumber)?.doubleValue, x.isFinite, y.isFinite {
            cursorSequence = sampleSequence
            tabletPoint = Point(x,y); lastCursorAt = now
        }
        if DesktopBuild.standalone, ready, !desktopConfigured, !applyingProfile,
           settings.bool(forKey:"desktopSetup:\(stableDeviceID ?? "")"),
           let raw = m["profile"] as? String, let reported = DesktopProfile(rawValue:raw),
           reported == desktopProfile,
           (reported != .external || (remoteMonitors.count == 1 && workspaceDisplays.hasExternal)),
           (reported != .laptop || workspaceDisplays.hasBuiltin) {
            desktopConfigured = true;desktopIssue = nil;resumingDesktop = false
            rebuildDisplayCache();syncRemoteConfig();setStatus(desktopSummary)
        }
        switch type {
        case "hello":
            if selectedPeer != nil {
                guard !ready else { failed("중복된 Windows 연결 정보를 받았습니다"); return }
                incomingControl.reconnect()
            }
            let expectedProtocol = selectedPeer == nil ? 1 : 2
            guard m["nativeCursor"] as? Bool == true, (m["protocol"] as? NSNumber)?.intValue == expectedProtocol else { failed("Windows 에이전트와 Mac 앱을 함께 최신 버전으로 업데이트하세요"); return }
            tabletLocked = (m["locked"] as? Bool) ?? false
            lastFailureKind = nil
            if lastDiscoveredCount == nil || lastDiscoveredCount == 0 { lastDiscoveredCount = 1 }
            ready = true; reconnectAttempt = 0; directDeadline = nil
            activeTransport = connectingTransport
            activeDeviceLabel = selectedDirectTablet?.label ?? selectedDevice?.label ?? selectedPeer?.name
            if let target = selectedDirectTablet {
                settings.set(target.tabletFingerprint, forKey: "lastDirectTabletFingerprint")
                owner.resume(after: epoch)
                directConnectedAt = now
                transportReason = nil
            }
            shareLog.notice("transport ready: \(self.activeTransport ?? "unknown", privacy: .public)")
            installTap()
            syncWatchdog()
            tabletOverlay = m["edgeOverlay"] as? Bool == true
            stableDeviceID = m["deviceId"] as? String
            peerDisplayInputs = Set((m["displayInputs"] as? [NSNumber] ?? []).map { $0.uint32Value })
            if let name = m["deviceName"] as? String, !name.isEmpty { remoteDeviceName = name }
            syncRemoteConfig()
            let readyText = hasTrackpadPermission ? "준비됨 · 연결된 화면 끝으로 이동하세요" : "준비됨 · 트랙패드 멀티터치를 쓰려면 입력 모니터링 권한을 허용하세요"
            setStatus(hasPermission ? (tabletLocked ? "상대 기기 잠금을 풀면 사용할 수 있습니다" : readyText) : "연결됨 · Mac 손쉬운 사용 권한이 필요합니다")
            if DesktopBuild.standalone { setStatus("연결됨 · 사용할 화면 구성을 선택하고 적용하세요") }
            // The next authenticated state/pong carries Windows' applied profile.
            // Do not change display modes solely because the network reconnected.
        case "enter":
            guard selectedPeer != nil, sharingEnabled, !applyingProfile,
                  m["source"] as? String == "windows", owner.state != .entering, hasPermission else {
                if selectedPeer != nil { sendTransport(["type": "rejected", "source": "windows", "epoch": epoch, "reason": "entry_unavailable"]) }
                return
            }
            if owner.state == .remote { returnToMac() }
            guard incomingControl.enter(epoch: epoch) else {
                sendTransport(["type": "rejected", "source": "windows", "epoch": epoch, "reason": "stale_epoch"]); return
            }
            let pos = (m["position"] as? NSNumber)?.doubleValue ?? 0.5
            let edgeStr = (m["edge"] as? String) ?? layout.edge.rawValue
            let enterEdge = Edge(rawValue: edgeStr) ?? layout.edge
            let requestedScreen = (m["targetScreen"] as? NSNumber)?.uint32Value
            let targetScreen = requestedScreen.flatMap { id in cachedScreens.first(where: { $0.id == id }) } ?? freeArrangement.bridges()
                .first(where: { $0.macEdge == enterEdge })
                .flatMap { br in cachedScreens.first(where: { $0.id == br.macScreenID }) }
                ?? macScreen
            exchange.entering()
            macInjectorReturnEdge = enterEdge
            macInjector.enter(epoch: epoch, edge: enterEdge, position: pos, screen: targetScreen)
            setTransportInteractive(true); syncWatchdog()
            sendTransport(["type": "entered", "source": "windows", "epoch": epoch])
            let pt = macInjector.position
            transition.returned(screen: targetScreen, edge: enterEdge, point: pt, direction: Point(0, 0))
            setStatus("\(remoteDeviceName ?? "Windows PC")에서 Mac 조작 중 · 화면 끝에서 복귀")
        case "pointer":
            guard macInjector.active else { return }
            let rawDX = (m["dx"] as? NSNumber)?.doubleValue ?? 0
            let rawDY = (m["dy"] as? NSNumber)?.doubleValue ?? 0
            guard rawDX.isFinite, rawDY.isFinite else { return }
            let dx = min(32767, max(-32767, rawDX)), dy = min(32767, max(-32767, rawDY))
            let btns = (m["buttons"] as? NSNumber)?.intValue ?? 0
            let retEdge = macInjectorReturnEdge ?? layout.edge
            let targetScreen = macInjector.targetScreen.id != 0 ? macInjector.targetScreen : macScreen
            let res = macInjector.handlePointer(dx: dx, dy: dy, newButtons: btns, screen: targetScreen, returnEdge: retEdge,
                                               screens: cachedScreens, bridges: freeArrangement.bridges(), requiresBridge: usingFreeArrangement)
            if transition.isReceiving {
                transition.updateReceive(screen:macInjector.targetScreen,point:macInjector.position,direction:Point(dx,dy))
            }
            if res.exited {
                transition.dismiss()
                exchange.leaving()
                macInjectorReturnEdge = nil
                sendTransport(["type": "leave", "source": "windows", "epoch": macInjector.epoch,
                               "edge": (res.edge ?? retEdge).rawValue, "position": res.position, "targetMonitor": res.monitorID ?? ""])
                incomingControl.leave(); setTransportInteractive(false); syncWatchdog()
                setStatus("준비됨 · 연결된 화면 끝으로 이동하세요")
            }
        case "scroll":
            guard macInjector.active else { return }
            let sx = (m["x"] as? NSNumber)?.doubleValue ?? 0
            let sy = (m["y"] as? NSNumber)?.doubleValue ?? 0
            guard sx.isFinite, sy.isFinite else { return }
            macInjector.handleScroll(x: min(127,max(-127,sx)), y: min(127,max(-127,sy)))
        case "keyboard":
            guard macInjector.active, let report = m["report"] as? [Int] else { return }
            macInjector.handleKeyboardReport(report, commandAsControl: commandAsControl, repeatUsage: m["repeatUsage"] as? Int ?? 0)
        case "leave":
            if selectedPeer != nil, m["source"] as? String == "mac" {
                guard epoch == owner.epoch, owner.state != .local else { return }
                returnToMac(reason: "준비됨 · 화면 끝으로 이동하세요")
                return
            }
            if selectedPeer != nil, !incomingControl.matches(epoch) { return }
            macInjectorReturnEdge = nil
            if macInjector.active {
                macInjector.leave()
                incomingControl.leave(); setTransportInteractive(false); syncWatchdog()
                setStatus("준비됨 · 연결된 화면 끝으로 이동하세요")
            }
        case "entered":
            if selectedPeer != nil, m["source"] as? String != "mac" { return }
            guard owner.acknowledge(epoch:epoch,now:now) else { return }
            remoteEnteredAt = now
            returnEdgePush.reset()
            HandoffTrace.write("entered epoch=\(epoch) native=\(tabletPoint) pending=\(pending.count) focus=\(NSApp.isActive)")
            guard capture.engaged, NSApp.isActive else { returnToMac(reason:"Mac 입력 제어를 확보하지 못해 복귀했습니다"); return }
            capsLock = entryFlags.contains(.maskAlphaShift)
            keyboard.modifiers = modifiers(entryFlags); sendKeyboard()
            let saved = pending; pending.removeAll()
            if let frame = entryTrackpadFrame, !frame.contacts.isEmpty {
                sendInput(["type":"touchpad","c":frame.contacts,"t":frame.scanTime100Us,"b":0])
            }
            entryTrackpadFrame = nil
            let acknowledgement = DispatchTime.now().uptimeNanoseconds
            var budget = EntryMotionBudget()
            for (type, event) in saved where owner.state == .remote {
                if selectedPeer == nil && motionTypes.contains(type) {
                    let delta = Point(event.getDoubleValueField(.mouseEventDeltaX), event.getDoubleValueField(.mouseEventDeltaY))
                    guard let carry = budget.take(delta, sampleTime: event.timestamp, acknowledgement: acknowledgement) else { continue }
                    event.setDoubleValueField(.mouseEventDeltaX, value: carry.x)
                    event.setDoubleValueField(.mouseEventDeltaY, value: carry.y)
                }
                handleRemote(type, event)
            }
            if owner.state == .remote { setStatus("\(remoteDeviceName ?? "연결된 기기") 조작 중 · 화면 끝에서 Mac으로 돌아오기") }
        case "rejected":
            if selectedPeer != nil, m["reason"] as? String == "invalid_token" { failed("Windows 연결 키가 올바르지 않습니다"); return }
            if selectedPeer != nil, m["source"] as? String != "mac" { return }
            if epoch == owner.epoch { returnToMac(reason:"갤탭 진입 보류 · \(reason(m["reason"] as? String))") }
        case "revoked":
            if selectedPeer != nil {
                if m["source"] as? String == "windows" {
                    guard incomingControl.matches(epoch) else { return }
                    returnToMac(reason: "Windows 입력 제어가 종료됐습니다"); return
                }
                guard m["source"] as? String == "mac", owner.state != .local else { return }
            }
            if epoch == owner.epoch {
                let r = m["reason"] as? String
                if r == "edge_return" {
                    let pos = (m["position"] as? NSNumber)?.doubleValue ?? 0.5
                    let retEdge = (m["edge"] as? String).flatMap(Edge.init(rawValue:)) ?? layout.edge
                    let b = (lastRemoteMacScreenID.flatMap { id in cachedScreens.first(where: { $0.id == id }) } ?? macScreen).bounds
                    let clamped = min(0.98, max(0.02, pos))
                    let restore: Point
                    switch retEdge {
                    case .left: restore = Point(b.x + 4, b.y + b.height * clamped)
                    case .right: restore = Point(b.maxX - 4, b.y + b.height * clamped)
                    case .top: restore = Point(b.x + b.width * clamped, b.y + 4)
                    case .bottom: restore = Point(b.x + b.width * clamped, b.maxY - 4)
                    }
                    returnToMac(reason: "준비됨 · 연결된 화면 끝으로 이동하세요", point: restore, exitDelta: Point(0, 0))
                } else {
                    returnToMac(reason:"Mac으로 복귀 · \(reason(r))")
                }
            }
        case "state":
            if DesktopBuild.standalone, desktopConfigured, !applyingProfile,
               let raw = m["profile"] as? String, let profile = DesktopProfile(rawValue:raw), profile != desktopProfile {
                returnToMac()
                desktopProfile = profile == .laptop && !workspaceDisplays.hasBuiltin ? .independent : profile
                try? workspaceDisplays.apply(desktopProfile)
                rebuildDisplayCache();syncRemoteConfig();settings.set(desktopProfile.rawValue,forKey:"desktopProfile")
                setStatus("Windows에서 화면 구성을 변경했습니다")
            }
            if tabletLocked && owner.state != .local { returnToMac(reason:"갤탭이 잠겨 Mac으로 돌아왔습니다") }
        case "ack":
            if let sample = timingSample, (m["seq"] as? NSNumber)?.uint64Value == sample.sequence,
               let received = (m["receivedNs"] as? NSNumber)?.int64Value,
               let submitted = (m["submittedNs"] as? NSNumber)?.int64Value {
                HandoffTrace.write("pointer timing transport=\(activeTransport ?? "unknown") seq=\(sample.sequence) rttMs=\((now-sample.sent)*1000) androidSubmitMs=\(Double(submitted-received)/1e6)")
                timingSample = nil
            }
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
        checkDirectRecovery()
        if !enabled {
            if DesktopBuild.standalone { autoConnectPeersIfDiscovered(NetworkTransport.currentPeers()); return }
            // Only the Galaxy Tab (ADB) is reached automatically here; Direct TLS sessions are started with
            // fresh single-use tokens from the authenticated MacTab control channel.
            // Each probe spawns `adb devices`, so back off while no device is attached (2s -> 30s).
            if autoConnect, !manualStop, !autoProbeInFlight, now - lastAutoProbeAt >= autoProbeInterval {
                lastAutoProbeAt = now
                autoProbeInFlight = true
                ADBTransport.devices { [weak self] result in
                    guard let self else { return }
                    self.autoProbeInFlight = false
                    if case .success(let list) = result, !list.isEmpty {
                        self.autoProbeInterval = 2.0
                        self.autoConnectIfDiscovered(list)
                    } else {
                        self.autoProbeInterval = min(30.0, self.autoProbeInterval * 2)
                    }
                }
            }
            return
        }
        if owner.timedOut(now:now) { returnToMac(reason:"입력 응답이 늦어 Mac으로 돌아왔습니다") }
        if macInjector.active && now-lastReceive > 0.7 { returnToMac(reason: "Windows 응답이 늦어 로컬 입력으로 복귀했습니다") }
        if selectedPeer != nil, ready, followMonitorInput, !applyingProfile, now >= nextDisplayProbe {
            nextDisplayProbe = now + 2
            sendTransport(["type": "displayProbe", "requestId":desktopRequestID])
        }
        if capture.engaged {
            if !NSApp.isActive { returnToMac(reason:"Mac 앱으로 전환해 입력 공유를 되돌렸습니다") }
            else { capture.hold() }
        }
        if owner.state == .local && edgePush.lastContact > 0 && now-edgePush.lastContact > 0.55 {
            edgePush.reset(); transition.cancelSending()
            if tabletOverlay { sendTransport(["type":"transition","phase":"cancel"]) }
            syncTrackpadMode(); syncWatchdog()
        }
        let heartbeatTimeout = owner.state == .local ? 4.0 : 2.0
        if ready && lastReceive > 0 && now - lastReceive > heartbeatTimeout {
            stopTransports(); failed("연결 응답이 없어 다시 연결합니다"); return
        }
        if ready && tap == nil && hasPermission { installTap(); syncWatchdog(); setStatus(DesktopBuild.standalone ? desktopSummary : "준비됨 · 연결된 화면 끝으로 이동하세요") }
    }
    private func save() {
        guard !isPreview else { return }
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
        if selectedPeer == nil { trackpad.start() }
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
            localKeys.removeAll()
            returnToMac(reason:"입력 수집이 중단돼 Mac으로 돌아왔습니다")
            if type == .tapDisabledByTimeout, let tap { CGEvent.tapEnable(tap:tap,enable:true) }
            return false
        }
        if e.getIntegerValueField(.eventSourceUserData) == MacInputInjector.injectedUserData {
            return false
        }
        if macInjector.active {
            if [.mouseMoved, .leftMouseDragged, .rightMouseDragged, .otherMouseDragged].contains(type) {
                macInjector.notePhysicalPosition(e.location)
            }
            let key = UInt16(e.getIntegerValueField(.keyboardEventKeycode))
            if type == .keyDown && key == 53 && e.flags.contains([.maskControl, .maskAlternate]) {
                exchange.cancel()
                returnToMac(reason: "복구 단축키로 Windows 입력 공유를 해제했습니다")
                return true
            }
            // Physical local input can also initiate a handoff; injected input
            // was filtered above and must never be re-transmitted.
        }
        if [.mouseMoved,.leftMouseDragged,.rightMouseDragged,.otherMouseDragged].contains(type) {
            let raw = Point(e.getDoubleValueField(.mouseEventDeltaX),e.getDoubleValueField(.mouseEventDeltaY))
            let corrected = warpMotion.filter(raw, now: now)
            if raw != corrected {
                HandoffTrace.write("warp-corrected raw=\(raw) corrected=\(corrected)")
                e.setDoubleValueField(.mouseEventDeltaX,value:corrected.x)
                e.setDoubleValueField(.mouseEventDeltaY,value:corrected.y)
            }
        }
        let key = UInt16(e.getIntegerValueField(.keyboardEventKeycode))
        if type == .keyDown { localKeys.insert(key) }
        if type == .keyUp { localKeys.remove(key) }
        if type == .keyDown && key == 53 && e.flags.contains([.maskControl,.maskAlternate]) && exchange.hasPendingOperation {
            exchange.cancel(); if owner.state == .local { return true }
        }
        if type == .keyDown && key == 53 && e.flags.contains([.maskControl,.maskAlternate]) && owner.state != .local {
            exchange.cancel()
            returnToMac(reason:"복구 단축키로 Mac에 돌아왔습니다"); return true
        }
        if gestureTypes.contains(type.rawValue) {
            return owner.state != .local
        }
        guard enabled, ready, sharingEnabled, !applyingProfile else { return false }
        if owner.state != .remote && owner.state != .entering && exchange.handlePasteEvent(type,e) { return true }
        if owner.state == .entering {
            if (motionTypes.contains(type) || type == .scrollWheel), trackpad.ownsPointerEvent(e, now: now) { return true }
            if selectedPeer == nil && motionTypes.contains(type), pending.last?.0 == type {
                // Keep the last sample and its timestamp; preserve button/key boundaries.
                if let copy = e.copy() { pending[pending.count - 1] = (type, copy) }
            } else if type == .mouseMoved, let last = pending.last, last.0 == .mouseMoved {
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
            var hovering = false
            if !tabletLocked, validLayout, !macInjector.hasHeldInput,
               CGEventSource.buttonState(.combinedSessionState,button:.left) == false,
               CGEventSource.buttonState(.combinedSessionState,button:.right) == false {
                pruneReleasedLocalKeys()
                if localKeys.isEmpty {
                if edgePush.lastContact == 0 { hovering = updateEdgeHover(p) }
                if usingFreeArrangement {
                    let fa = freeArrangement
                    if let hit = screens.lazy.compactMap({ s -> (MacScreen, EdgeBridge, Point)? in
                        guard let c = fa.crossing(at: p, macScreen: s) else { return nil }
                        return (s, c.bridge, c.winPoint)
                    }).first {
                        let (hitScreen, br, winPt) = hit
                        let outward = outwardDelta(d, edge: br.macEdge)
                        if edgePush.lastContact > 0 || outward > 0 {
                            let wasIdle = edgePush.lastContact == 0
                            let commit = edgePush.pushSmooth(outward: outward, atBoundary: true, now: now)
                            if wasIdle && edgePush.lastContact > 0 { syncTrackpadMode(); syncWatchdog() }
                            if edgePush.lastContact > 0 || commit {
                                transition.sending(screen: hitScreen, edge: br.macEdge, point: p, progress: edgePush.progress, direction: d)
                                if commit {
                                    return commitEnterFree(at: p, macScreen: hitScreen, bridge: br, winPoint: winPt, flags: e.flags)
                                }
                                return false
                            }
                        }
                    }
                } else if let target = layout.boundaryPoint(at:p,mac:macScreen.bounds,width:targetWidth,height:targetHeight) {
                    // Raw finger frames drive the tablet edge. Let Quartz move the local cursor normally.
                    if selectedPeer == nil && trackpad.ownsPointerEvent(e, now: now) { return false }
                    let outward = outwardDelta(d, edge: layout.edge)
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
                }
            }
            if edgePush.lastContact > 0 {
                edgePush.reset(); transition.cancelSending()
                if tabletOverlay { sendTransport(["type":"transition","phase":"cancel"]) }
                syncTrackpadMode(); syncWatchdog()
            }
            if !hovering { transition.endHover() }
        }
        return false
    }
    /// Shows the approach bead while the cursor is inside the recognition zone of a tablet edge.
    private func updateEdgeHover(_ p: Point) -> Bool {
        let margin = EdgeTransition.zone + 1
        if usingFreeArrangement {
            let fa = freeArrangement
            for s in screens {
                if let c = fa.crossing(at: p, macScreen: s, margin: margin) {
                    transition.hover(screen: s, edge: c.bridge.macEdge, point: p)
                    return true
                }
            }
        } else if layout.boundaryPoint(at: p, mac: macScreen.bounds, width: targetWidth, height: targetHeight, margin: margin) != nil {
            transition.hover(screen: macScreen, edge: layout.edge, point: p)
            return true
        }
        return false
    }
    private func outwardDelta(_ d: Point, edge: Edge? = nil) -> Double {
        switch edge ?? layout.edge { case .left: return -d.x; case .right: return d.x; case .top: return -d.y; case .bottom: return d.y }
    }
    private func commitEnterFree(at p: Point, macScreen: MacScreen, bridge: EdgeBridge, winPoint: Point, flags: CGEventFlags) -> Bool {
        exchange.leaving()
        if macInjector.active { returnToMac() }
        let epoch = owner.enter(now: now); entryFlags = flags; pending.removeAll(); entryTrackpadFrame = nil
        lastRemoteMacScreenID = macScreen.id
        syncTrackpadMode(); syncWatchdog()
        HandoffTrace.write("enter-free epoch=\(epoch) mac=\(p) win=\(winPoint) mon=\(bridge.winMonitor.id)")
        let r = macScreen.bounds
        entryPoint = Point(min(r.maxX - 3, max(r.x + 3, p.x)), min(r.maxY - 3, max(r.y + 3, p.y)))
        transition.sent()
        capture.acquire(screen: macScreen) { [weak self] acquired in
            guard let self, self.owner.state == .entering, self.owner.epoch == epoch else { return }
            guard acquired else { self.returnToMac(reason: "Mac 입력을 전용으로 제어하지 못해 전환을 취소했습니다"); return }
            self.setTransportInteractive(true)
            let payload: [String: Any] = [
                "type": "enter",
                "epoch": epoch,
                "x": winPoint.x,
                "y": winPoint.y,
                "edge": bridge.winEdge.rawValue,
                "targetMonitor": bridge.winMonitor.id,
                "bridges": self.freeArrangement.bridges().map { $0.toPayload() },
                "ignoredMonitors": Array(self.hiddenRemoteMonitorIDs).sorted(),
            ]
            if self.selectedPeer == nil { self.owner.tabletRequestSent(now: self.now) }
            self.sendTransport(payload)
        }
        onUpdate?(); return true
    }
    private func pruneReleasedLocalKeys() {
        guard !localKeys.isEmpty else { return }
        localKeys = localKeys.filter { CGEventSource.keyState(.combinedSessionState, key: CGKeyCode($0)) }
    }
    private func commitEnter(at p:Point,target:Point,delta d:Point,flags:CGEventFlags) -> Bool {
        exchange.leaving()
        if selectedPeer != nil, macInjector.active { returnToMac() }
        cursorSequence = 0; lastInwardSequence = 0
        let epoch = owner.enter(now:now); entryFlags = flags; pending.removeAll(); entryTrackpadFrame = nil
        syncTrackpadMode(); syncWatchdog()
        HandoffTrace.write("enter epoch=\(epoch) mac=\(p) target=\(target)")
        let r = macScreen.bounds
        entryPoint = Point(min(r.maxX-3,max(r.x+3,p.x)),min(r.maxY-3,max(r.y+3,p.y)))
        transition.sent()
        let params = tabletEdgeParams(tabletPos: target, delta: d)
        capture.acquire(screen:macScreen) { [weak self] acquired in
            guard let self, self.owner.state == .entering, self.owner.epoch == epoch else { return }
            guard acquired else { self.returnToMac(reason:"Mac 입력을 전용으로 제어하지 못해 전환을 취소했습니다"); return }
            self.setTransportInteractive(true)
            let mon = self.activeTargetMonitor
            let enterX = (mon?.x ?? 0) + target.x
            let enterY = (mon?.y ?? 0) + target.y
            var payload: [String: Any] = ["type":"enter","epoch":epoch,"x":enterX,"y":enterY,"edge":params.edge,"position":params.position]
            if let mon { payload["targetMonitor"] = mon.id }
            if self.tabletOverlay {
                payload["tilt"] = params.tilt
            }
            if self.selectedPeer == nil { self.owner.tabletRequestSent(now: self.now) }
            self.sendTransport(payload)
        }
        onUpdate?(); return true
    }
    private func tabletEdgeParams(tabletPos:Point,delta:Point) -> (edge:String,position:Double,tilt:Double) {
        let dampedTilt = { (tangent: Double, normal: Double) -> Double in
            let denom = hypot(tangent, max(12.0, abs(normal) + 12.0))
            let raw = denom > 0.001 ? tangent / denom : 0.0
            return min(0.70, max(-0.70, raw))
        }
        let tw = max(1.0, targetWidth), th = max(1.0, targetHeight)
        switch layout.edge {
        case .left:
            return ("right", tabletPos.y/th, dampedTilt(delta.y, delta.x))
        case .right:
            return ("left", tabletPos.y/th, dampedTilt(delta.y, delta.x))
        case .top:
            return ("bottom", tabletPos.x/tw, dampedTilt(delta.x, delta.y))
        case .bottom:
            return ("top", tabletPos.x/tw, dampedTilt(delta.x, delta.y))
        }
    }
    private func previewEdge(at point:Point,target:Point,progress:Double,delta:Point) {
        transition.sending(screen:macScreen,edge:layout.edge,point:point,progress:progress,direction:delta)
        guard tabletOverlay, (progress >= 1 || now-lastPreviewAt >= 0.016) else { return }
        lastPreviewAt = now
        let p = tabletEdgeParams(tabletPos: target, delta: delta)
        sendTransport(["type":"transition","phase":"peek","edge":p.edge,"position":p.position,"progress":progress,"tilt":p.tilt])
    }
    private func handleTrackpadFrame(_ frame: TrackpadManager.Frame) {
        guard enabled, ready else { return }
        if owner.state == .local {
            pruneReleasedLocalKeys()
            guard !tabletLocked, validLayout, !frame.button, buttons == 0, localKeys.isEmpty,
                  CGEventSource.buttonState(.combinedSessionState, button: .left) == false,
                  CGEventSource.buttonState(.combinedSessionState, button: .right) == false,
                  let delta = frame.singleFingerDelta,
                  let cgPos = CGEvent(source: nil)?.location else { return }
            let p = Point(cgPos.x, cgPos.y)
            guard let target = layout.boundaryPoint(at: p, mac: macScreen.bounds, width: targetWidth, height: targetHeight, margin: 2.5) else { return }
            let outward = outwardDelta(delta)
            guard outward > 0.1 || (selectedPeer == nil && edgePush.lastContact > 0) else { return }
            let wasIdle = edgePush.lastContact == 0
            let commit = edgePush.pushSmooth(outward: outward, atBoundary: true, now: now)
            if wasIdle && edgePush.lastContact > 0 { syncTrackpadMode(); syncWatchdog() }
            if edgePush.lastContact == 0 {
                transition.cancelSending()
                if tabletOverlay { sendTransport(["type":"transition", "phase":"cancel"]) }
                syncTrackpadMode(); syncWatchdog()
                return
            }
            previewEdge(at: p, target: target, progress: edgePush.progress, delta: delta)
            if commit { _ = commitEnter(at: p, target: target, delta: delta, flags: CGEvent(source: nil)?.flags ?? []) }
            return
        }
        if owner.state == .entering {
            // The first absolute contact is Android's baseline. Replaying the path
            // before the ACK would accelerate the pointer a second time.
            entryTrackpadFrame = frame
            return
        }
        guard owner.state == .remote else { return }
        if !frame.button, buttons == 0, keyboard.keys.isEmpty, canUseExitPosition,
           now - lastRemoteButtonReleaseAt > 0.12,
           let delta = frame.singleFingerDelta,
           let p = shouldReturnAcrossEdge(delta: delta) {
            returnToMac(reason:"Mac 조작 중 · 화면 끝에서 갤탭으로 이동",point:p,exitDelta:delta); return
        }
        sendInput(["type":"touchpad","c":frame.contacts,"t":frame.scanTime100Us,"b":frame.button ? 1 : 0])
        if let delta = frame.singleFingerDelta, outwardDelta(delta) > 0 { lastInwardSequence = owner.sequence }
    }
    private func isAtReturnBoundary() -> Bool {
        guard tabletWidth > 6, tabletHeight > 6 else { return false }
        switch layout.edge {
        case .right: return tabletPoint.x <= 2.5
        case .left: return tabletPoint.x >= tabletWidth - 3.5
        case .bottom: return tabletPoint.y <= 2.5
        case .top: return tabletPoint.y >= tabletHeight - 3.5
        }
    }
    private func shouldReturnAcrossEdge(delta: Point) -> Point? {
        guard now - remoteEnteredAt >= 0.14 else {
            returnEdgePush.reset()
            return nil
        }
        let atBoundary = isAtReturnBoundary()
        guard atBoundary else {
            returnEdgePush.reset()
            return nil
        }
        let returnOutward = -outwardDelta(delta)
        let exitPt = layout.exit(at: tabletPoint, delta: delta, mac: macScreen.bounds, width: tabletWidth, height: tabletHeight)
        guard let exitPt else {
            _ = returnEdgePush.pushSmooth(outward: returnOutward, atBoundary: true, now: now)
            return nil
        }
        if returnEdgePush.pushSmooth(outward: returnOutward, atBoundary: true, now: now) {
            returnEdgePush.reset()
            return exitPt
        }
        return nil
    }
    private func handleRemote(_ type:CGEventType,_ e:CGEvent) {
        switch type {
        case .mouseMoved,.leftMouseDragged,.rightMouseDragged,.otherMouseDragged:
            if trackpad.ownsPointerEvent(e, now: now) { return }
            let delta = Point(e.getDoubleValueField(.mouseEventDeltaX),e.getDoubleValueField(.mouseEventDeltaY))
            if HandoffTrace.enabled && now-lastMotionTrace > 0.1 {
                lastMotionTrace = now
                HandoffTrace.write("remote event=\(e.location) delta=\(delta) native=\(tabletPoint) age=\(now-lastCursorAt) seq=\(owner.sequence) focus=\(NSApp.isActive)")
            }
            if selectedPeer == nil, !trackpad.physicalButton && buttons == 0 && keyboard.keys.isEmpty && canUseExitPosition,
               now - lastRemoteButtonReleaseAt > 0.12,
               let p = shouldReturnAcrossEdge(delta: delta) {
                returnToMac(reason:"Mac 조작 중 · 화면 끝에서 갤탭으로 이동",point:p,exitDelta:delta); return
            }
            fractionX += delta.x * pointerSpeed; fractionY += delta.y * pointerSpeed
            let dx = Int(fractionX.rounded()), dy = Int(fractionY.rounded()); fractionX -= Double(dx); fractionY -= Double(dy)
            if dx != 0 || dy != 0 {
                sendInput(["type":"pointer","dx":max(-32767,min(32767,dx)),"dy":max(-32767,min(32767,dy)),"buttons":buttons])
                if outwardDelta(Point(Double(dx),Double(dy))) > 0 { lastInwardSequence = owner.sequence }
            }
        case .leftMouseDown,.rightMouseDown,.otherMouseDown,.leftMouseUp,.rightMouseUp,.otherMouseUp:
            let down = type == .leftMouseDown || type == .rightMouseDown || type == .otherMouseDown
            if down, (type == .leftMouseDown || type == .rightMouseDown), trackpad.ownsPointerEvent(e, now: now) {
                trackpad.pushButtonState(true); return
            }
            if !down, (type == .leftMouseUp || type == .rightMouseUp), trackpad.physicalButton,
               (buttons == 0 || trackpad.ownsPointerEvent(e, now: now)) {
                lastRemoteButtonReleaseAt = now
                trackpad.pushButtonState(false); return
            }
            let bit = 1 << min(4,max(0,Int(e.getIntegerValueField(.mouseEventButtonNumber))))
            if down { buttons |= bit } else { buttons &= ~bit; if buttons == 0 { lastRemoteButtonReleaseAt = now } }
            sendInput(["type":"pointer","dx":0,"dy":0,"buttons":buttons])
        case .scrollWheel:
            let continuous = e.getIntegerValueField(.scrollWheelEventIsContinuous) != 0
            let phase = e.getIntegerValueField(.scrollWheelEventScrollPhase)
            let momentum = e.getIntegerValueField(.scrollWheelEventMomentumPhase)
            if selectedPeer == nil && continuous && (trackpad.ownsPointerEvent(e, now: now) || phase != 0 || momentum != 0) { return }
            let x = e.getDoubleValueField(continuous ? .scrollWheelEventPointDeltaAxis2 : .scrollWheelEventDeltaAxis2)
            let y = e.getDoubleValueField(continuous ? .scrollWheelEventPointDeltaAxis1 : .scrollWheelEventDeltaAxis1)
            let naturalSign = (selectedPeer != nil && continuous) ? -1.0 : 1.0
            let gain = scrollSpeed * (reverseScroll ? -1.0 : 1.0) * naturalSign / (continuous ? 16.0 : 1.0)
            let sx = max(-127, min(127, x * gain)), sy = max(-127, min(127, y * gain))
            if sx != 0 || sy != 0 { sendInput(["type":"scroll","x":sx,"y":sy]) }
        case .keyDown,.keyUp:
            let key = UInt16(e.getIntegerValueField(.keyboardEventKeycode))
            // Map macOS F18 (kVK_F18=79, commonly bound via Karabiner for Korean/English toggle) to USB HID LANG1 (0x90).
            guard let usage: UInt8 = (key == 79 ? 0x90 : KeyMap.usage[key]) else { return }
            keyboard.modifiers = modifiers(e.flags,tab:key == 48)
            keyboard.key(usage,down:type == .keyDown)
            sendKeyboard(repeatUsage: selectedPeer != nil && type == .keyDown && e.getIntegerValueField(.keyboardEventAutorepeat) != 0 ? Int(usage) : 0)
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
        if DesktopBuild.standalone {
            if flags.contains(.maskCommand) { m |= 8 }
            return outgoingShortcuts.macToWindows(m,tab:tab,enabled:commandAsControl)
        }
        if flags.contains(.maskCommand) { m |= commandAsControl ? (tab ? 4 : 1) : 8 }
        return m
    }
    func retryDesktopConnection() {
        guard selectedPeer != nil else{return}
        if enabled {stop()}
        start()
    }
    func configureDesktopOptions(switchInput: Bool, followInput: Bool) {
        switchMonitorInput = switchInput; followMonitorInput = followInput
        settings.set(switchInput, forKey: "switchMonitorInput")
        settings.set(followInput, forKey: "followMonitorInput")
        nextDisplayProbe = 0
    }
    func applyDesktopProfile(_ profile: DesktopProfile, switchInputOverride: Bool? = nil) {
        guard !isPreview else { setStatus("미리보기 · 화면 구성은 변경하지 않습니다"); return }
        guard selectedPeer != nil, ready else { setStatus("Windows PC에 먼저 연결하세요"); return }
        guard !applyingProfile else { return }
        if desktopConfigured && profile == desktopProfile && desktopIssue == nil &&
            (profile != .external || remoteMonitors.count == 1) && !(switchInputOverride ?? switchMonitorInput) {
            syncRemoteConfig();setStatus(desktopSummary);return
        }
        if profile == .laptop && !workspaceDisplays.hasBuiltin { desktopIssue = "맥북 화면을 열거나 Dell을 Mac에서 사용하도록 선택하세요"; setStatus(desktopIssue!); return }
        if (switchInputOverride ?? switchMonitorInput) && !peerDisplayInputs.contains(macInputSource) {
            desktopIssue = "자동 입력 전환을 쓰려면 Windows 에이전트도 0.2.2로 업데이트하세요. 수동 전환은 자동 전환을 끄고 사용할 수 있습니다."
            setStatus(desktopIssue!); return
        }
        desktopIssue = nil
        returnToMac()
        let named = remoteMonitors.filter { ($0.model + " " + $0.name).localizedCaseInsensitiveContains("AW2525HM") }
        let fullHD = remoteMonitors.filter { $0.width == 1920 && $0.height == 1080 }
        let shared = named.count == 1 ? named[0] : (fullHD.count == 1 ? fullHD[0] : nil)
        let sharedID = shared.map { $0.devicePath.isEmpty ? $0.id : $0.devicePath }
            ?? settings.string(forKey: "sharedWindowsMonitor")
            ?? "AW2525HM"
        if !sharedID.isEmpty { settings.set(sharedID, forKey: "sharedWindowsMonitor") }
        do {
            if profile == .external { try workspaceDisplays.apply(profile) }
        } catch { setStatus(error.localizedDescription); return }
        applyingProfile = true; pendingDesktopProfile = profile; desktopRequestID &+= 1
        let request = desktopRequestID
        syncRemoteConfig()
        sendTransport(["type": "displayProfile", "requestId": request, "profile": profile.rawValue,
                       "sharedMonitor": sharedID, "inputSource":macInputSource, "switchInput": switchInputOverride ?? switchMonitorInput])
        setStatus("화면 구성을 전환하는 중…")
        DispatchQueue.main.asyncAfter(deadline: .now() + 12) { [weak self] in
            guard let self, self.applyingProfile, self.desktopRequestID == request else { return }
            self.applyingProfile = false; self.pendingDesktopProfile = nil; self.desktopConfigured = false
            self.desktopIssue = "Windows에서 화면 구성 응답을 받지 못했습니다. 에이전트를 확인하고 다시 시작하세요."
            self.syncRemoteConfig(); self.setStatus(self.desktopIssue!)
        }
    }
    private func desktopProfileReply(_ message: [String: Any]) {
        guard applyingProfile, (message["requestId"] as? NSNumber)?.uint64Value == desktopRequestID,
              let pending = pendingDesktopProfile else { return }
        applyingProfile = false; pendingDesktopProfile = nil
        guard message["success"] as? Bool == true else {
            desktopIssue = message["message"] as? String ?? "화면 구성을 적용하지 못했습니다"
            try? workspaceDisplays.apply(desktopProfile)
            syncRemoteConfig(); setStatus(message["message"] as? String ?? "화면 구성을 적용하지 못했습니다")
            return
        }
        do { try workspaceDisplays.apply(pending) }
        catch { desktopIssue = "Mac 화면 배치를 적용하지 못했습니다: \(error.localizedDescription)"; setStatus(desktopIssue!); return }
        desktopProfile = pending
        desktopConfigured = true
        settings.set(true,forKey:"desktopSetup:\(stableDeviceID ?? "")")
        if let width = (message["width"] as? NSNumber)?.doubleValue { tabletWidth = width }
        if let height = (message["height"] as? NSNumber)?.doubleValue { tabletHeight = height }
        if let shared = message["sharedMonitor"] as? String, !shared.isEmpty { settings.set(shared, forKey: "sharedWindowsMonitor") }
        settings.set(pending.rawValue, forKey: "desktopProfile")
        _ = parseMonitors(from: message)
        rebuildDisplayCache(); syncRemoteConfig()
        setStatus(message["message"] as? String ?? pending.title)
    }
    private func desktopProbeReply(_ message: [String: Any]) {
        guard (message["requestId"] as? NSNumber)?.uint64Value == desktopRequestID else { return }
        let resume = resumingDesktop
        resumingDesktop = false
        guard resume || followMonitorInput else { return }
        guard message["success"] as? Bool == true,
              let input = (message["inputSource"] as? NSNumber)?.uint32Value,
              let profile = DesktopProfile.forInput(input,hasBuiltin:workspaceDisplays.hasBuiltin,independent:desktopProfile == .independent,macInput:macInputSource) else {
            if resume { setStatus("연결됨 · 모니터 입력을 자동 조회할 수 없어 화면 구성을 직접 선택해야 합니다") }
            return
        }
        if resume || profile != desktopProfile { applyDesktopProfile(profile,switchInputOverride:false) }
    }
    func restoreLocalDesktop() { if DesktopBuild.standalone { workspaceDisplays.restore() } }
    func restoreWindowsDesktop() { applyDesktopProfile(workspaceDisplays.hasBuiltin ? .laptop : .independent) }
    private func sendKeyboard(repeatUsage: Int = 0) {
        var message: [String: Any] = ["type": "keyboard", "report": keyboard.report.map(Int.init)]
        if repeatUsage > 0 { message["repeatUsage"] = repeatUsage }
        sendInput(message)
    }
    private func sendInput(_ message:[String:Any]) {
        guard owner.state == .remote else { return }
        let sequence = owner.nextSequence()
        var m = message
        m["epoch"] = owner.epoch
        m["seq"] = sequence
        if HandoffTrace.enabled, selectedPeer == nil, message["type"] as? String == "pointer", now >= nextTimingSample {
            timingSample = (sequence, now)
            nextTimingSample = now + 0.25
            m["ack"] = true
        }
        sendTransport(m)
    }
}
