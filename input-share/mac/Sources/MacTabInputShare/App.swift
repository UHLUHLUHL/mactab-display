import AppKit
import InputShareCore

@main
enum Entry {
    static func main() {
        if CommandLine.arguments.contains("--native-drag-probe") { NativeDragProbe.run(); return }
        if CommandLine.arguments.contains("--check-exchange-clipboard") { ExchangeBroker.checkClipboardWorker(); return }
        if CommandLine.arguments.contains("--check-desktop") { DesktopChecks.run(); return }
        if let index = CommandLine.arguments.firstIndex(of:"--preview-desktop"), CommandLine.arguments.indices.contains(index+1) {
            DesktopPreview.render(to:URL(fileURLWithPath:CommandLine.arguments[index+1]));return
        }
        if CommandLine.arguments.contains("--preview-desktop-window") { DesktopPreview.show(); return }
        HandoffTrace.configure()
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        if CommandLine.arguments.contains("--check-capture") {
            let check = CaptureCheck()
            app.delegate = check
            withExtendedLifetime(check) { app.run() }
            return
        }
        if CommandLine.arguments.contains("--preview-transition") {
            let preview = TransitionPreview()
            app.delegate = preview
            withExtendedLifetime(preview) { app.run() }
            return
        }
        let delegate = AppDelegate()
        app.delegate = delegate
        withExtendedLifetime(delegate) { app.run() }
    }
}

final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate {
    let controller = ShareController()
    lazy var hostBridge = HostBridge(controller: controller)
    var window: ShareWindow!
    private var desktopStatus: NSStatusItem?
    private var suppressInitialWindow = CommandLine.arguments.contains("--background")
    func applicationDidFinishLaunching(_ notification: Notification) {
        if DesktopBuild.standalone { installDesktopMenu() }
        window = ShareWindow(controller:controller)
        if DesktopBuild.standalone {
            let status = NSStatusBar.system.statusItem(withLength:NSStatusItem.squareLength)
            status.button?.image = NSImage(systemSymbolName:"keyboard",accessibilityDescription:"Mac Windows 입력 공유")
            let menu = NSMenu()
            menu.addItem(withTitle:"설정 및 기기 배치",action:#selector(showWindow),keyEquivalent:"")
            menu.addItem(withTitle:"Mac으로 입력 복귀",action:#selector(returnToMac),keyEquivalent:"")
            menu.addItem(withTitle:"Windows 듀얼 화면 복귀",action:#selector(restoreWindows),keyEquivalent:"")
            menu.addItem(.separator())
            menu.addItem(withTitle:"종료",action:#selector(quit),keyEquivalent:"q")
            for item in menu.items {item.target=self}
            status.menu=menu;desktopStatus=status
        }
        window.window?.delegate = self
        controller.onUpdate = { [weak self] in
            guard let self else { return }
            if self.window.window?.isVisible == true { self.window.refresh() }
            if !DesktopBuild.standalone { self.hostBridge.publish() }
            self.desktopStatus?.button?.toolTip = self.controller.status
        }
        if !DesktopBuild.standalone { hostBridge.publish(force: true) }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) { [weak self] in
            guard let self, !self.suppressInitialWindow else { return }
            self.showWindow()
        }
    }
    private func installDesktopMenu() {
        let main = NSMenu()
        let application = NSMenuItem(); let appMenu = NSMenu(title:"입력 공유")
        appMenu.addItem(withTitle:"입력 공유 종료",action:#selector(quit),keyEquivalent:"q").target = self
        application.submenu = appMenu;main.addItem(application)
        let editing = NSMenuItem();let editMenu = NSMenu(title:"편집")
        for (title,action,key) in [("실행 취소","undo:","z"),("잘라내기","cut:","x"),("복사","copy:","c"),("붙여넣기","paste:","v"),("모두 선택","selectAll:","a")] {
            let item = editMenu.addItem(withTitle:title,action:NSSelectorFromString(action),keyEquivalent:key)
            item.keyEquivalentModifierMask = [.command];item.isEnabled = true
        }
        editing.submenu = editMenu;main.addItem(editing);NSApp.mainMenu = main
    }
    func application(_ application: NSApplication, open urls: [URL]) {
        if DesktopBuild.standalone { showWindow(); return }
        if hostBridge.handle(
            urls: urls,
            showWindow: { [weak self] in self?.showWindow() },
            refreshDevices: { [weak self] in self?.window?.refreshDevices() },
            quit: { [weak self] in self?.quit() }
        ) {
            suppressInitialWindow = true
        }
    }
    func windowWillClose(_ notification: Notification) {
        if !controller.enabled {
            quit()
        }
    }
    @objc func showWindow() {
        suppressInitialWindow = false; window.refresh(); window.showWindow(nil); NSApp.activate(ignoringOtherApps:true)
        if !DesktopBuild.standalone { window.refreshDevices() }
    }
    @objc func returnToMac() { controller.returnToMac(reason:"Mac으로 돌아왔습니다") }
    @objc func restoreWindows() { controller.restoreWindowsDesktop() }
    func applicationShouldHandleReopen(_ sender:NSApplication,hasVisibleWindows:Bool)->Bool {showWindow();return true}
    @objc func stop() { controller.stop() }
    @objc func quit() { controller.stop(); controller.restoreLocalDesktop(); if !DesktopBuild.standalone { hostBridge.markStopped() }; NSApp.terminate(nil) }
    func applicationWillTerminate(_ notification: Notification) { controller.stop(); controller.restoreLocalDesktop(); ADBTransport.stopServer(); if !DesktopBuild.standalone { hostBridge.markStopped() } }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender:NSApplication) -> Bool { false }
}

final class ShareWindow: NSWindowController {
    let controller: ShareController
    private let statusLabel = NSTextField(wrappingLabelWithString:"")
    private let profileLabel = NSTextField(labelWithString:"")
    private let monitorsRow = NSStackView()
    private var lastMonitorsSignature = ""
    private let devices = NSPopUpButton(frame:.zero,pullsDown:false)
    private let connectionButton = NSButton(title:"연결",target:nil,action:nil)
    private let permissionButton = NSButton(title:"입력 제어 권한 설정",target:nil,action:nil)
    private let side = NSSegmentedControl(labels:Edge.allCases.map(\.korean),trackingMode:.selectOne,target:nil,action:nil)
    private let pointer = NSSlider(value:0.4,minValue:0.1,maxValue:2,target:nil,action:nil)
    private let scroll = NSSlider(value:1,minValue:0.25,maxValue:3,target:nil,action:nil)
    private let pointerValue = NSTextField(labelWithString:"")
    private let scrollValue = NSTextField(labelWithString:"")
    private let command = NSButton(checkboxWithTitle:"Command를 편집 단축키로",target:nil,action:nil)
    private let caps = NSButton(checkboxWithTitle:"Caps Lock으로 한영 전환",target:nil,action:nil)
    private let reverse = NSButton(checkboxWithTitle:"스크롤 방향 반전",target:nil,action:nil)
    private let autoConnect = NSButton(checkboxWithTitle:"자동 연결",target:nil,action:nil)
    private let reconnect = NSButton(checkboxWithTitle:"자동 재연결",target:nil,action:nil)
    private let desktopProfiles = NSPopUpButton(frame: .zero, pullsDown: false)
    private let automaticInput = NSButton(checkboxWithTitle: "Dell 입력도 자동 전환 (DP ↔ HDMI 1)", target: nil, action: nil)
    private let followInput = NSButton(checkboxWithTitle: "모니터에서 입력을 바꾸면 구성도 따라가기", target: nil, action: nil)
    private let applyProfileButton = NSButton(title: "구성 적용", target: nil, action: nil)
    private let clipboardSharing = NSButton(checkboxWithTitle:"클립보드·파일 공유",target:nil,action:nil)
    private let exchangeStatus = NSTextField(wrappingLabelWithString:"")
    private var discovered: [TabletDevice] = []
    private var discoveredPeers: [NetworkPeer] = []
    private var manualPeers: [NetworkPeer] = []
    private enum DeviceEntry {
        case androidDirect(DirectTabletTarget)
        case android(TabletDevice)
        case windows(NetworkPeer)
        var label: String {
            switch self {
            case .androidDirect(let t): return t.label
            case .android(let d): return d.label
            case .windows(let p): return p.label
            }
        }
    }
    private var entries: [DeviceEntry] = []
    private let canvas: ArrangementView
    private var desktopPane: DesktopSharePane?

    init(controller:ShareController) {
        self.controller = controller; canvas = ArrangementView(controller:controller)
        let w = NSWindow(contentRect:NSRect(x:0,y:0,width:840,height:705),styleMask:[.titled,.closable,.miniaturizable,.resizable],backing:.buffered,defer:false)
        w.title = "MacTab 입력 공유"; w.minSize = NSSize(width:740,height:670); w.center(); w.isReleasedWhenClosed = false
        if DesktopBuild.standalone {
            w.title = "Mac ↔ Windows 입력 공유"
            w.setContentSize(NSSize(width: 900, height: 940)); w.minSize = NSSize(width: 800, height: 900)
        }
        super.init(window:w)
        if DesktopBuild.standalone {
            w.setContentSize(NSSize(width:800,height:840));w.minSize = NSSize(width:760,height:620)
            let pane = DesktopSharePane(controller:controller);desktopPane = pane;w.contentView = pane
            clipboardSharing.target = self;clipboardSharing.action = #selector(changeClipboardSharing)
            let cancelTransfer = NSButton(title:"전송 취소",target:self,action:#selector(cancelTransfer))
            exchangeStatus.font = .systemFont(ofSize:11);exchangeStatus.textColor = .secondaryLabelColor
            pane.addAdvancedControls([row(clipboardSharing,cancelTransfer),exchangeStatus])
            return
        }
        if let data = controller.settings.data(forKey: "manualNetworkPeers"),
           let saved = try? JSONDecoder().decode([NetworkPeer].self, from: data) {
            let valid = saved.filter { ShareController.isValidNetworkPeer($0) }
            manualPeers = valid
            if valid.count != saved.count, let encoded = try? JSONEncoder().encode(valid) {
                controller.settings.set(encoded, forKey: "manualNetworkPeers")
            }
        }
        build(); refresh()
        if !controller.isPreview { refreshDevices() }
    }
    private var peerDiscoveryStarted = false
    /// Windows peer discovery (Bonjour, UDP beacons, a /24 TCP scan) only feeds this window's device menu,
    /// so it starts the first time the window is shown instead of on every background launch.
    private func startPeerDiscoveryIfNeeded() {
        guard !peerDiscoveryStarted, !controller.isPreview else { return }
        peerDiscoveryStarted = true
        _ = NetworkTransport.startDiscovery { [weak self] peers in
            self?.discoveredPeers = peers
            self?.rebuildDeviceMenu()
        }
    }
    required init?(coder:NSCoder) { fatalError("init(coder:) has not been implemented") }

    private func build() {
        let root = NSStackView(); root.orientation = .vertical; root.alignment = .leading; root.spacing = 16
        root.translatesAutoresizingMaskIntoConstraints = false
        window!.contentView!.addSubview(root)
        NSLayoutConstraint.activate([
            root.leadingAnchor.constraint(equalTo:window!.contentView!.leadingAnchor,constant:24),
            root.trailingAnchor.constraint(equalTo:window!.contentView!.trailingAnchor,constant:-24),
            root.topAnchor.constraint(equalTo:window!.contentView!.topAnchor,constant:22),
            root.bottomAnchor.constraint(lessThanOrEqualTo:window!.contentView!.bottomAnchor,constant:-20)
        ])
        let title = NSTextField(labelWithString:"두 화면, 하나의 키보드와 마우스")
        if DesktopBuild.standalone { title.stringValue = "두 컴퓨터, 어느 쪽 키보드와 마우스로든" }
        title.font = .systemFont(ofSize:23,weight:.semibold); root.addArrangedSubview(title)
        let description = NSTextField(labelWithString:"갤럭시탭 또는 Windows PC를 연결하고, 화면 끝에서 입력을 넘겨주세요.")
        if DesktopBuild.standalone { description.stringValue = "LG는 Windows, Dell은 DP / HDMI 1. 화면 끝에서 Mac과 Windows를 오갑니다." }
        description.textColor = .secondaryLabelColor; root.addArrangedSubview(description)

        devices.target = self; devices.action = #selector(selectDevice)
        devices.setAccessibilityLabel("연결할 갤럭시탭")
        if DesktopBuild.standalone {devices.setAccessibilityLabel("연결할 Windows PC")}
        let refresh = NSButton(title:"새로고침",target:self,action:#selector(refreshDevices))
        let pairADB = NSButton(title:"무선 ADB 페어링",target:self,action:#selector(openWirelessADBPairing))
        let manualIP = NSButton(title:"PC IP 연결",target:self,action:#selector(addManualIP))
        connectionButton.target = self; connectionButton.action = #selector(toggleConnection); connectionButton.bezelStyle = .rounded
        let devicesRow = DesktopBuild.standalone
            ? row(devices,refresh,manualIP,connectionButton)
            : row(devices,refresh,pairADB,manualIP,connectionButton)
        root.addArrangedSubview(devicesRow)
        devices.widthAnchor.constraint(greaterThanOrEqualToConstant:320).isActive = true
        statusLabel.font = .systemFont(ofSize:13,weight:.medium); root.addArrangedSubview(statusLabel)
        if DesktopBuild.standalone {
            let label = NSTextField(labelWithString: "화면 사용 방식")
            label.font = .systemFont(ofSize: 15, weight: .semibold)
            root.addArrangedSubview(label)
            desktopProfiles.addItems(withTitles: DesktopProfile.allCases.map(\.title))
            desktopProfiles.selectItem(at: DesktopProfile.allCases.firstIndex(of: controller.desktopProfile) ?? 1)
            applyProfileButton.target = self; applyProfileButton.action = #selector(applyDesktopProfile)
            root.addArrangedSubview(row(desktopProfiles, applyProfileButton))
            for option in [automaticInput, followInput] { option.target = self; option.action = #selector(changeDesktopOptions) }
            automaticInput.state = controller.switchMonitorInput ? .on : .off
            followInput.state = controller.followMonitorInput ? .on : .off
            root.addArrangedSubview(row(automaticInput))
            root.addArrangedSubview(row(followInput))
            clipboardSharing.target = self; clipboardSharing.action = #selector(changeClipboardSharing)
            let cancelTransfer = NSButton(title:"전송 취소",target:self,action:#selector(cancelTransfer))
            root.addArrangedSubview(row(clipboardSharing,cancelTransfer))
            exchangeStatus.font = .systemFont(ofSize:11); exchangeStatus.textColor = .secondaryLabelColor
            root.addArrangedSubview(exchangeStatus)
        }

        let layoutTitle = NSTextField(labelWithString:"기기 배치")
        layoutTitle.font = .systemFont(ofSize:15,weight:.semibold)
        profileLabel.textColor = .secondaryLabelColor
        profileLabel.font = .systemFont(ofSize:11)
        root.addArrangedSubview(row(layoutTitle, profileLabel))
        canvas.translatesAutoresizingMaskIntoConstraints = false; root.addArrangedSubview(canvas)
        canvas.widthAnchor.constraint(equalTo:root.widthAnchor).isActive = true
        canvas.heightAnchor.constraint(equalToConstant:250).isActive = true
        side.target = self; side.action = #selector(changeSide); side.setAccessibilityLabel("빠른 배치 방향")
        let resetLayout = NSButton(title:"배치 초기화",target:self,action:#selector(resetArrangement))
        let hint = NSTextField(labelWithString:"모니터를 자유롭게 드래그해 배치하세요 (가장자리 자석 스냅)")
        hint.textColor = .secondaryLabelColor; hint.font = .systemFont(ofSize:11)
        hint.lineBreakMode = .byTruncatingTail
        root.addArrangedSubview(row(side,resetLayout,hint))

        monitorsRow.orientation = .horizontal
        monitorsRow.alignment = .centerY
        monitorsRow.spacing = 10
        monitorsRow.isHidden = true
        root.addArrangedSubview(monitorsRow)

        pointer.target = self; pointer.action = #selector(changePointer); pointer.setAccessibilityLabel("포인터 속도")
        scroll.target = self; scroll.action = #selector(changeScroll); scroll.setAccessibilityLabel("스크롤 속도")
        pointer.widthAnchor.constraint(equalToConstant:160).isActive = true
        scroll.widthAnchor.constraint(equalToConstant:160).isActive = true
        root.addArrangedSubview(row(NSTextField(labelWithString:"포인터"),pointer,pointerValue,NSTextField(labelWithString:"스크롤"),scroll,scrollValue))
        for button in [command,caps,reverse,autoConnect,reconnect] { button.target = self; button.action = #selector(changeOptions) }
        root.addArrangedSubview(row(command,caps))
        root.addArrangedSubview(row(reverse,autoConnect,reconnect))
        permissionButton.target = self; permissionButton.action = #selector(permission)
        let emergency = NSTextField(labelWithString:"긴급 복귀: Control + Option + Escape")
        emergency.textColor = .secondaryLabelColor; emergency.font = .systemFont(ofSize:11)
        root.addArrangedSubview(row(permissionButton,emergency))
        if DesktopBuild.standalone {
            let restore = NSTextField(labelWithString:"Windows 키보드: Ctrl + Alt + Shift + F12로 듀얼 화면 복구")
            restore.font = .systemFont(ofSize:11); restore.textColor = .secondaryLabelColor
            root.addArrangedSubview(restore)
        }
    }
    private func row(_ views:NSView...) -> NSStackView {
        let row = NSStackView(views:views); row.orientation = .horizontal; row.alignment = .centerY; row.spacing = 12
        return row
    }
    @objc private func changeClipboardSharing() { controller.sharesClipboard = clipboardSharing.state == .on }
    @objc private func cancelTransfer() { controller.exchange.cancel() }
    func refresh() {
        clipboardSharing.state = controller.sharesClipboard ? .on : .off
        exchangeStatus.stringValue = controller.exchange.status
        if let pane = desktopPane {pane.refresh();return}
        statusLabel.stringValue = controller.validLayout ? controller.status : "다른 Mac 화면과 겹칩니다. 상대 기기를 바깥쪽 가장자리로 옮기세요."
        if !DesktopBuild.standalone, let active = controller.activeDeviceLabel, controller.ready {
            statusLabel.stringValue += "\n" + active
            if controller.activeTransport == "adb", let reason = controller.transportReason {
                statusLabel.stringValue += " · " + reason
            }
        }
        if controller.usingFreeArrangement {
            let mode = controller.isClamshellMode ? "클램쉘 모드" : "노트북 내장 화면 포함"
            let hiddenCount = controller.hiddenRemoteMonitorIDs.count
            if hiddenCount > 0 {
                profileLabel.stringValue = "\(mode) · 제외된 모니터 \(hiddenCount)대 커서 차단 중 · 배치 자동 기억"
            } else {
                profileLabel.stringValue = "\(mode) · Mac \(controller.screens.count)대 / Windows \(controller.remoteMonitors.count)대 배치 자동 기억"
            }
        } else {
            profileLabel.stringValue = controller.isClamshellMode ? "클램쉘 모드" : ""
        }
        if DesktopBuild.standalone {
            profileLabel.stringValue = "\(controller.isClamshellMode ? "클램쉘" : "맥북 화면 포함") · Mac 화면 \(controller.screens.count)개 / Windows 화면 \(controller.remoteMonitors.count)개"
        }
        syncMonitorsRow()
        connectionButton.title = controller.enabled ? "중지" : "연결"
        permissionButton.isHidden = controller.hasPermission
        permissionButton.title = "입력 제어 권한 설정"
        devices.isEnabled = !controller.enabled
        if DesktopBuild.standalone {
            applyProfileButton.isEnabled = controller.ready && !controller.applyingProfile
            desktopProfiles.isEnabled = !controller.applyingProfile
        }
        side.selectedSegment = Edge.allCases.firstIndex(of:controller.layout.edge) ?? 1
        pointer.doubleValue = controller.pointerSpeed; scroll.doubleValue = controller.scrollSpeed
        pointerValue.stringValue = String(format:"%.2f×",controller.pointerSpeed)
        scrollValue.stringValue = String(format:"%.2f×",controller.scrollSpeed)
        command.state = controller.commandAsControl ? .on : .off
        caps.state = controller.capsAsLanguage ? .on : .off
        reverse.state = controller.reverseScroll ? .on : .off
        autoConnect.state = controller.autoConnect ? .on : .off
        reconnect.state = controller.autoReconnect ? .on : .off
        canvas.needsDisplay = true
    }
    @objc func refreshDevices() {
        guard !controller.isPreview else { return }
        if DesktopBuild.standalone || window?.isVisible == true {
            startPeerDiscoveryIfNeeded()
            NetworkTransport.refreshDiscovery()
            discoveredPeers = NetworkTransport.currentPeers()
        }
        if DesktopBuild.standalone { rebuildDeviceMenu(); return }
        ADBTransport.devices { [weak self] result in
            guard let self else { return }
            switch result {
            case .success(let list):
                self.discovered = list
                self.rebuildDeviceMenu()
                self.controller.noteDiscovered(list)
                self.controller.autoConnectIfDiscovered(list)
            case .failure(let error):
                self.discovered = []
                self.rebuildDeviceMenu()
                if self.entries.isEmpty { self.statusLabel.stringValue = error.localizedDescription }
            }
        }
    }
    private func rebuildDeviceMenu() {
        var allPeers = discoveredPeers + manualPeers.filter { m in
            ShareController.isValidNetworkPeer(m) &&
            !discoveredPeers.contains(where: { $0.id == m.id || $0.endpoint == m.endpoint })
        }
        if let current = controller.selectedPeer,
           ShareController.isValidNetworkPeer(current),
           !allPeers.contains(where: { $0.id == current.id || $0.endpoint == current.endpoint }) {
            allPeers.append(current)
        }
        if DesktopBuild.standalone { allPeers = NetworkPeer.desktopPeers(allPeers) }
        var directEntries: [DeviceEntry] = []
        if let activeDirect = controller.selectedDirectTablet {
            directEntries.append(.androidDirect(activeDirect))
        }
        entries = directEntries + discovered.map { .android($0) } + allPeers.map { .windows($0) }
        devices.removeAllItems()
        devices.addItems(withTitles: entries.isEmpty ? [DesktopBuild.standalone ? "Windows PC 탐색 중 · 에이전트 실행 확인" : "기기 탐색 중 · 갤탭 MacTab(Shizuku) 또는 무선 디버깅 확인"] : entries.map(\.label))

        var selectedIdx: Int?
        if let peer = controller.selectedPeer {
            if DesktopBuild.standalone {
                selectedIdx = NetworkPeer.selectedIndex(in:allPeers,matching:peer)
            } else {
                selectedIdx = entries.firstIndex {
                    if case .windows(let p) = $0 {
                        return p.id == peer.id || p.endpoint == peer.endpoint
                    }
                    return false
                }
            }
        } else if let direct = controller.selectedDirectTablet {
            selectedIdx = entries.firstIndex { if case .androidDirect(let t) = $0 { return t.id == direct.id }; return false }
        } else if let dev = controller.selectedDevice {
            selectedIdx = entries.firstIndex { if case .android(let d) = $0 { return d.serial == dev.serial }; return false }
        }
        if selectedIdx == nil && controller.selectedPeer == nil && !entries.isEmpty {
            selectedIdx = entries.firstIndex { if case .androidDirect = $0 { return true }; return false }
                ?? entries.firstIndex { if case .android(let d) = $0 { return d.model.hasPrefix("SM_X") }; return false }
                ?? 0
        }
        if let idx = selectedIdx, entries.indices.contains(idx) {
            devices.selectItem(at: idx)
            if !controller.enabled { applySelectedEntry(entries[idx]) }
        }
        connectionButton.isEnabled = !entries.isEmpty || controller.enabled
        if DesktopBuild.standalone { refresh() }
    }
    private func applySelectedEntry(_ entry: DeviceEntry) {
        switch entry {
        case .androidDirect(let t):
            controller.selectedPeer = nil
            controller.selectedDevice = nil
            controller.selectedDirectTablet = t
        case .android(let d):
            controller.selectedPeer = nil
            controller.selectedDirectTablet = nil
            controller.selectedDevice = d
        case .windows(let p):
            controller.selectedDevice = nil
            controller.selectedDirectTablet = nil
            controller.selectedPeer = p
        }
    }
    @objc private func selectDevice() {
        let index = devices.indexOfSelectedItem
        if entries.indices.contains(index) { applySelectedEntry(entries[index]) }
        if DesktopBuild.standalone { refresh() }
    }
    @objc private func applyDesktopProfile() {
        guard DesktopProfile.allCases.indices.contains(desktopProfiles.indexOfSelectedItem) else { return }
        controller.applyDesktopProfile(DesktopProfile.allCases[desktopProfiles.indexOfSelectedItem])
    }
    @objc private func changeDesktopOptions() {
        controller.configureDesktopOptions(switchInput: automaticInput.state == .on, followInput: followInput.state == .on)
    }
    @objc private func openWirelessADBPairing() {
        let alert = NSAlert()
        alert.messageText = "무선 ADB 페어링 (폴백 연결)"
        alert.informativeText = "갤탭의 ‘설정 → 개발자 옵션 → 무선 디버깅 → 페어링 코드로 기기 페어링’ 화면을 연 뒤 IP:포트와 6자리 코드를 입력하세요."
        alert.addButton(withTitle: "페어링")
        alert.addButton(withTitle: "취소")

        let container = NSView(frame: NSRect(x: 0, y: 0, width: 320, height: 82))
        let endpointField = NSTextField(frame: NSRect(x: 0, y: 54, width: 320, height: 24))
        endpointField.placeholderString = "IP:포트 (예: 192.168.0.10:37123 · 자동 탐색 중…)"
        let codeField = NSTextField(frame: NSRect(x: 0, y: 24, width: 320, height: 24))
        codeField.placeholderString = "6자리 페어링 코드"
        let hint = NSTextField(labelWithString: "Bonjour로 페어링 포트를 자동 탐색하고 있습니다…")
        hint.font = .systemFont(ofSize: 11)
        hint.textColor = .secondaryLabelColor
        hint.frame = NSRect(x: 0, y: 0, width: 320, height: 18)
        container.addSubview(endpointField)
        container.addSubview(codeField)
        container.addSubview(hint)
        alert.accessoryView = container

        ADBTransport.discoverPairingServices { services in
            if let first = services.first {
                if endpointField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    endpointField.stringValue = first.endpoint
                }
                hint.stringValue = "자동 탐색됨: \(first.endpoint) (\(first.instance))"
            } else {
                hint.stringValue = "자동 탐색 안 됨 · 갤탭 화면의 IP:포트를 직접 입력하세요"
            }
        }

        alert.window.initialFirstResponder = codeField
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        let endpoint = endpointField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        let code = codeField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        statusLabel.stringValue = "무선 ADB 페어링 중…"
        ADBTransport.pairWireless(endpoint: endpoint, code: code) { [weak self] result in
            guard let self else { return }
            switch result {
            case .success:
                self.statusLabel.stringValue = "무선 ADB 페어링 완료 · 갤탭을 다시 찾는 중"
                self.refreshDevices()
            case .failure(let err):
                let errAlert = NSAlert()
                errAlert.messageText = "무선 ADB 페어링 실패"
                errAlert.informativeText = err.localizedDescription
                errAlert.runModal()
                self.statusLabel.stringValue = err.localizedDescription
            }
        }
    }

    @objc private func addManualIP() {
        let alert = NSAlert()
        alert.messageText = "Windows PC IP 연결"
        alert.informativeText = "Windows 에이전트가 실행 중인 PC의 IP 또는 host:port를 입력하세요. (기본 포트: 49200)"
        alert.addButton(withTitle: "연결")
        alert.addButton(withTitle: "취소")
        let input = NSTextField(frame: NSRect(x: 0, y: 0, width: 260, height: 24))
        input.placeholderString = "예: 192.168.0.10 또는 192.168.0.10:49200"
        alert.accessoryView = input
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        let raw = input.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !raw.isEmpty else { return }
        let parts = raw.split(separator: ":", maxSplits: 1).map(String.init)
        let host = parts[0].trimmingCharacters(in: .whitespacesAndNewlines)
        let port = (parts.count > 1 ? UInt16(parts[1].trimmingCharacters(in: .whitespacesAndNewlines)) : nil) ?? 49200
        let peer = NetworkPeer(id: "host:\(host):\(port)", name: "Windows PC", endpoint: .hostPort(host: host, port: port))
        guard ShareController.isValidNetworkPeer(peer) else {
            let err = NSAlert()
            err.messageText = "올바르지 않은 PC 주소입니다"
            err.informativeText = "포트 번호(예: 49200)만 입력할 수 없습니다. IP 주소나 호스트 이름을 입력하세요.\n예: 192.168.0.10 또는 192.168.0.10:49200"
            err.runModal()
            return
        }
        manualPeers.removeAll { $0.id == peer.id || $0.endpoint == peer.endpoint }
        manualPeers.append(peer)
        if let data = try? JSONEncoder().encode(manualPeers) {
            controller.settings.set(data, forKey: "manualNetworkPeers")
        }
        controller.selectedDevice = nil
        controller.selectedPeer = peer
        rebuildDeviceMenu()
        if !controller.enabled { controller.start() }
        refresh()
    }
    @objc private func toggleConnection() { if controller.enabled { controller.stop() } else { controller.start() }; refresh() }
    @objc private func permission() { controller.requestPermission() }
    @objc private func changeSide() {
        guard Edge.allCases.indices.contains(side.selectedSegment) else { return }
        controller.applyQuickEdge(Edge.allCases[side.selectedSegment])
    }
    @objc private func resetArrangement() {
        controller.resetFreeArrangement()
    }
    @objc private func toggleRemoteMonitor(_ sender: NSButton) {
        guard let monID = sender.identifier?.rawValue else { return }
        controller.setRemoteMonitorHidden(monID, hidden: sender.state == .off)
    }
    private func syncMonitorsRow() {
        guard controller.usingFreeArrangement, controller.remoteMonitors.count > 1 else {
            monitorsRow.isHidden = true
            if lastMonitorsSignature != "" {
                lastMonitorsSignature = ""
                monitorsRow.arrangedSubviews.forEach { monitorsRow.removeArrangedSubview($0); $0.removeFromSuperview() }
            }
            return
        }
        let sig = controller.remoteMonitors.map(\.id).joined(separator: ",")
            + "|" + controller.hiddenRemoteMonitorIDs.sorted().joined(separator: ",")
        monitorsRow.isHidden = false
        guard sig != lastMonitorsSignature else { return }
        lastMonitorsSignature = sig
        monitorsRow.arrangedSubviews.forEach { monitorsRow.removeArrangedSubview($0); $0.removeFromSuperview() }

        let label = NSTextField(labelWithString: "Windows 사용 모니터:")
        label.font = .systemFont(ofSize: 11, weight: .medium)
        label.textColor = .secondaryLabelColor
        monitorsRow.addArrangedSubview(label)

        let activeCount = controller.remoteMonitors.count - controller.hiddenRemoteMonitorIDs.count
        for mon in controller.remoteMonitors {
            let hidden = controller.hiddenRemoteMonitorIDs.contains(mon.id)
            let cb = NSButton(checkboxWithTitle: mon.name, target: self, action: #selector(toggleRemoteMonitor(_:)))
            cb.state = hidden ? .off : .on
            cb.font = .systemFont(ofSize: 11)
            cb.identifier = NSUserInterfaceItemIdentifier(mon.id)
            cb.isEnabled = hidden || activeCount > 1
            monitorsRow.addArrangedSubview(cb)
        }
        let note = NSTextField(labelWithString: "(체크 해제 시 Mac 화면으로 쓰고 커서 차단)")
        note.font = .systemFont(ofSize: 11)
        note.textColor = .secondaryLabelColor
        note.lineBreakMode = .byTruncatingTail
        monitorsRow.addArrangedSubview(note)
    }
    @objc private func changePointer() { controller.pointerSpeed = pointer.doubleValue; refresh() }
    @objc private func changeScroll() { controller.scrollSpeed = scroll.doubleValue; refresh() }
    @objc private func changeOptions() {
        controller.commandAsControl = command.state == .on; controller.capsAsLanguage = caps.state == .on
        controller.reverseScroll = reverse.state == .on; controller.autoConnect = autoConnect.state == .on; controller.autoReconnect = reconnect.state == .on
    }
}

final class ArrangementView: NSView {
    private let controller: ShareController
    private var dragOrigin: NSPoint?
    private var dragNodeIndex: Int?
    private var dragStartOrigin = Point(0,0)
    private var startCenter = Point(0,0)
    private var drawScale = 1.0
    private var origin = Point(0,0)
    override var isFlipped: Bool { true }
    init(controller:ShareController) {
        self.controller = controller; super.init(frame:.zero)
        setAccessibilityLabel("기기 배치. 화면을 드래그하거나 아래 방향 버튼을 사용하세요.")
    }
    required init?(coder:NSCoder) { fatalError("init(coder:) has not been implemented") }
    override func draw(_ dirtyRect:NSRect) {
        NSColor.controlBackgroundColor.setFill(); NSBezierPath(roundedRect:bounds,xRadius:14,yRadius:14).fill()
        if controller.usingFreeArrangement {
            let nodes = controller.freeArrangement.nodes
            let all = nodes.map(\.rect)
            guard !all.isEmpty else { return }
            let minX = all.map(\.x).min()!, minY = all.map(\.y).min()!
            let maxX = all.map(\.maxX).max()!, maxY = all.map(\.maxY).max()!
            if dragOrigin == nil {
                drawScale = min((bounds.width-64)/max(1,maxX-minX),(bounds.height-48)/max(1,maxY-minY))
                origin = Point(minX-(bounds.width/drawScale-(maxX-minX))/2,minY-(bounds.height/drawScale-(maxY-minY))/2)
            }
            for guide in controller.freeArrangement.guides {
                let p0 = guide.isVertical ? viewPoint(Point(guide.coord, guide.start)) : viewPoint(Point(guide.start, guide.coord))
                let p1 = guide.isVertical ? viewPoint(Point(guide.coord, guide.end)) : viewPoint(Point(guide.end, guide.coord))
                let line = NSBezierPath()
                line.move(to: p0); line.line(to: p1)
                let pattern: [CGFloat] = [4, 3]
                line.setLineDash(pattern, count: 2, phase: 0)
                line.lineWidth = 1.2
                NSColor.controlAccentColor.withAlphaComponent(0.75).setStroke()
                line.stroke()
            }
            let bridges = controller.freeArrangement.bridges()
            let bridgedWinIDs = Set(bridges.map { $0.winMonitor.id })
            let bridgedMacIDs = Set(bridges.map { $0.macScreenID })
            for (idx, node) in nodes.enumerated() {
                let isDragged = dragNodeIndex == idx
                if node.isMac {
                    let isPrimary = node.macDisplayID == controller.macScreen.id
                    let hasBridge = node.macDisplayID.map { bridgedMacIDs.contains($0) } ?? false
                    let sub = isPrimary
                        ? (hasBridge ? "기준 화면 · 연결됨" : "기준 화면 · 드래그 이동")
                        : (hasBridge ? "보조 화면 · 연결됨" : "Mac 화면 · 드래그 이동")
                    tile(node.rect,
                         title: node.title,
                         subtitle: sub,
                         symbol: "laptopcomputer",
                         active: (!controller.isRemote && isPrimary) || isDragged,
                         accent: isDragged)
                } else {
                    let mon = node.winMonitor
                    let hasBridge = mon.map { bridgedWinIDs.contains($0.id) } ?? false
                    let isSelected = mon?.id == controller.activeTargetMonitor?.id
                    let sub = hasBridge
                        ? (controller.isRemote && isSelected ? "조작 중" : "가장자리 연결됨 · 드래그")
                        : "가장자리에 붙이면 연결"
                    tile(node.rect,
                         title: node.title,
                         subtitle: sub,
                         symbol: "desktopcomputer",
                         active: (controller.isRemote && isSelected) || isDragged,
                         accent: hasBridge || isSelected || isDragged)
                }
            }
            for br in bridges {
                guard let macNode = nodes.first(where: { $0.macDisplayID == br.macScreenID }) else { continue }
                let m = macNode.rect
                let seg: (Point, Point) = {
                    switch br.macEdge {
                    case .left:
                        return (Point(m.x, m.y + br.macMin * m.height), Point(m.x, m.y + br.macMax * m.height))
                    case .right:
                        return (Point(m.maxX, m.y + br.macMin * m.height), Point(m.maxX, m.y + br.macMax * m.height))
                    case .top:
                        return (Point(m.x + br.macMin * m.width, m.y), Point(m.x + br.macMax * m.width, m.y))
                    case .bottom:
                        return (Point(m.x + br.macMin * m.width, m.maxY), Point(m.x + br.macMax * m.width, m.maxY))
                    }
                }()
                let seam = NSBezierPath()
                seam.move(to: viewPoint(seg.0)); seam.line(to: viewPoint(seg.1))
                seam.lineWidth = 4
                seam.lineCapStyle = .round
                NSColor.controlAccentColor.withAlphaComponent(0.95).setStroke()
                seam.stroke()
            }
            return
        }

        let tiles = controller.remoteMonitorTiles
        let targetBounds = tiles.isEmpty ? [controller.tabletRect] : tiles.map(\.rect)
        let all = controller.screens.map(\.bounds) + targetBounds
        guard !all.isEmpty else { return }
        let minX = all.map(\.x).min()!, minY = all.map(\.y).min()!
        let maxX = all.map(\.maxX).max()!, maxY = all.map(\.maxY).max()!
        if dragOrigin == nil {
            drawScale = min((bounds.width-64)/max(1,maxX-minX),(bounds.height-48)/max(1,maxY-minY))
            origin = Point(minX-(bounds.width/drawScale-(maxX-minX))/2,minY-(bounds.height/drawScale-(maxY-minY))/2)
        }
        for s in controller.screens {
            tile(s.bounds,title:s.name,subtitle:s.id == controller.macScreen.id ? "연결 기준 화면" : "Mac 화면",symbol:"laptopcomputer",active:!controller.isRemote,accent:false)
        }
        if !tiles.isEmpty {
            let activeID = controller.activeTargetMonitor?.id
            for entry in tiles {
                let isSelected = entry.monitor.id == activeID
                let sub = isSelected
                    ? (controller.isRemote ? "조작 중" : "연결 대상 · 드래그해서 배치")
                    : "클릭하여 Mac과 연결"
                tile(entry.rect,
                     title: entry.monitor.name,
                     subtitle: sub,
                     symbol: "desktopcomputer",
                     active: isSelected ? controller.isRemote : false,
                     accent: isSelected)
            }
        } else {
            tile(controller.tabletRect,
                 title: controller.targetDisplayName,
                 subtitle: DesktopBuild.standalone ? "연결 후 Windows 모니터가 표시됩니다" : (controller.isRemote ? "조작 중" : "드래그해서 배치"),
                 symbol: DesktopBuild.standalone || controller.isWindowsTarget ? "desktopcomputer" : "ipad.landscape",
                 active: controller.isRemote,
                 accent: true)
        }
    }
    private func viewPoint(_ p:Point) -> NSPoint { NSPoint(x:(p.x-origin.x)*drawScale,y:(p.y-origin.y)*drawScale) }
    private func rect(_ r:Rect) -> NSRect { NSRect(x:(r.x-origin.x)*drawScale,y:(r.y-origin.y)*drawScale,width:r.width*drawScale,height:r.height*drawScale) }
    private func tile(_ r:Rect,title:String,subtitle:String,symbol:String,active:Bool,accent:Bool) {
        let box = rect(r).insetBy(dx:3,dy:3)
        let color = accent ? NSColor.controlAccentColor : NSColor.secondaryLabelColor
        color.withAlphaComponent(active ? 0.20 : 0.09).setFill()
        let path = NSBezierPath(roundedRect:box,xRadius:9,yRadius:9); path.fill()
        color.withAlphaComponent(active ? 0.9 : 0.35).setStroke(); path.lineWidth = active ? 2 : 1; path.stroke()
        let showSubtitle = box.height > 74
        let iconOffsetY: CGFloat = showSubtitle ? -26 : -14
        if box.height >= 44, let icon = NSImage(systemSymbolName:symbol,accessibilityDescription:nil) {
            icon.draw(in:NSRect(x:box.midX-11,y:box.midY+iconOffsetY-10,width:22,height:19))
        }
        let titleFont = NSFont.systemFont(ofSize: box.width < 120 ? 11 : 12.5, weight: .semibold)
        text(title,in:box,centerY:showSubtitle ? box.midY-2 : box.midY+8,font:titleFont,color:.labelColor,lineBreak:.byTruncatingMiddle)
        if showSubtitle {
            text(subtitle,in:box,centerY:box.midY+17,font:.systemFont(ofSize:10),color:.secondaryLabelColor,lineBreak:.byTruncatingTail)
        }
    }
    private func text(_ string:String,in box:NSRect,centerY:CGFloat,font:NSFont,color:NSColor,lineBreak:NSLineBreakMode = .byTruncatingMiddle) {
        let style = NSMutableParagraphStyle()
        style.alignment = .center
        style.lineBreakMode = lineBreak
        let attrs:[NSAttributedString.Key:Any] = [.font:font,.foregroundColor:color,.paragraphStyle:style]
        let pad: CGFloat = 6
        let h = ceil(font.ascender - font.descender + 4)
        let drawRect = NSRect(x:box.minX+pad,y:centerY-h/2,width:max(10,box.width-pad*2),height:h)
        (string as NSString).draw(with:drawRect,options:[.usesLineFragmentOrigin,.truncatesLastVisibleLine],attributes:attrs)
    }
    override func mouseDown(with event:NSEvent) {
        let p = convert(event.locationInWindow,from:nil)
        if controller.usingFreeArrangement {
            let nodes = controller.freeArrangement.nodes
            if let hit = nodes.enumerated().reversed().first(where: { rect($0.element.rect).contains(p) }) {
                let hitID = hit.element.id
                controller.returnToMac()
                if !hit.element.isMac, let mon = hit.element.winMonitor, controller.activeTargetMonitor?.id != mon.id {
                    controller.selectedMonitorID = mon.id
                }
                if let liveIdx = controller.freeArrangement.nodes.firstIndex(where: { $0.id == hitID }) {
                    dragOrigin = p
                    dragNodeIndex = liveIdx
                    let r = controller.freeArrangement.nodes[liveIdx].rect
                    dragStartOrigin = Point(r.x, r.y)
                    needsDisplay = true
                }
            }
            return
        }
        if let hit = controller.remoteMonitorTiles.first(where: { rect($0.rect).contains(p) }) {
            if controller.activeTargetMonitor?.id != hit.monitor.id {
                controller.returnToMac()
                controller.selectedMonitorID = hit.monitor.id
            }
            dragOrigin = p; startCenter = controller.tabletRect.center; controller.returnToMac()
        } else if rect(controller.tabletRect).contains(p) {
            dragOrigin = p; startCenter = controller.tabletRect.center; controller.returnToMac()
        } else if let s = controller.screens.first(where:{ rect($0.bounds).contains(p) }) {
            var l = controller.layout; l.displayID = s.id; l.offset = 0; controller.updateLayout(l)
        }
    }
    override func mouseDragged(with event:NSEvent) {
        guard let from = dragOrigin else { return }
        let p = convert(event.locationInWindow,from:nil)
        if let idx = dragNodeIndex, controller.usingFreeArrangement {
            let proposed = Point(dragStartOrigin.x+(p.x-from.x)/drawScale, dragStartOrigin.y+(p.y-from.y)/drawScale)
            controller.moveArrangeNode(at: idx, to: proposed, snapDistance: 16.0 / max(0.05, drawScale))
            needsDisplay = true
            return
        }
        let center = Point(startCenter.x+(p.x-from.x)/drawScale,startCenter.y+(p.y-from.y)/drawScale)
        var best: (Double,Layout)?
        let tw = controller.targetWidth, th = controller.targetHeight
        for screen in controller.screens {
            for edge in Edge.allCases {
                var l = controller.layout; l.displayID = screen.id; l.edge = edge
                let mac = screen.bounds
                let horizontal = edge == .left || edge == .right
                l.offset = horizontal ? (center.y-mac.center.y)/mac.height : (center.x-mac.center.x)/mac.width
                let centered = l.tabletRect(mac:mac,width:tw,height:th)
                let limit = horizontal ? (mac.height+centered.height)/2/mac.height-0.08 : (mac.width+centered.width)/2/mac.width-0.08
                l.offset = min(limit,max(-limit,l.offset))
                let target = l.tabletRect(mac:mac,width:tw,height:th).center
                let distance = hypot(target.x-center.x,target.y-center.y)
                if best == nil || distance < best!.0 { best = (distance,l) }
            }
        }
        if let best { controller.updateLayout(best.1) }
    }
    override func mouseUp(with event:NSEvent) {
        if let idx = dragNodeIndex, controller.usingFreeArrangement {
            dragOrigin = nil; dragNodeIndex = nil
            controller.finishArrangeDrag(at: idx)
            needsDisplay = true
            return
        }
        dragOrigin = nil; dragNodeIndex = nil; needsDisplay = true
    }
    override func menu(for event: NSEvent) -> NSMenu? {
        guard controller.usingFreeArrangement, controller.remoteMonitors.count > 1 else { return nil }
        let p = convert(event.locationInWindow, from: nil)
        guard let hit = controller.freeArrangement.nodes.enumerated().reversed().first(where: { rect($0.element.rect).contains(p) }),
              !hit.element.isMac,
              let mon = hit.element.winMonitor else { return nil }
        let menu = NSMenu()
        let activeCount = controller.remoteMonitors.count - controller.hiddenRemoteMonitorIDs.count
        if activeCount > 1 {
            let item = NSMenuItem(title: "\(mon.name) 제외 (Mac이 화면 사용 중)", action: #selector(excludeMonitorFromMenu(_:)), keyEquivalent: "")
            item.target = self
            item.representedObject = mon.id
            menu.addItem(item)
        }
        return menu.items.isEmpty ? nil : menu
    }
    @objc private func excludeMonitorFromMenu(_ sender: NSMenuItem) {
        guard let monID = sender.representedObject as? String else { return }
        controller.setRemoteMonitorHidden(monID, hidden: true)
    }
}
