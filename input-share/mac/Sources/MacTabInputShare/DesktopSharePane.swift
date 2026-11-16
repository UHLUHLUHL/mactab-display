import AppKit

/// The desktop flow is independent of the Galaxy Tab controls.
final class DesktopSharePane: NSView {
    private let controller: ShareController
    private let root = DesktopColumn()
    private let peers = NSPopUpButton(frame:.zero,pullsDown:false)
    private let connection = NSTextField(wrappingLabelWithString:"")
    private let state = NSTextField(wrappingLabelWithString:"")
    private let detail = NSTextField(wrappingLabelWithString:"")
    private let topology = NSTextField(wrappingLabelWithString:"")
    private let diagram = DesktopDeskView()
    private let displayNote = NSTextField(wrappingLabelWithString:"")
    private let shortcutNote = NSTextField(wrappingLabelWithString:"")
    private let mode = NSSegmentedControl(labels:["맥북 화면에서 Mac 사용","Dell에서 Mac 사용","Windows만 사용"],trackingMode:.selectOne,target:nil,action:nil)
    private let startButton = NSButton(title:"연결하고 공유 시작",target:nil,action:nil)
    private let disconnect = NSButton(title:"연결 해제",target:nil,action:nil)
    private let advanced = NSStackView()
    private let advancedButton = NSButton(title:"추가 설정 ▸",target:nil,action:nil)
    private let macInput = NSPopUpButton(frame:.zero,pullsDown:false)
    private let automatic = NSButton(checkboxWithTitle:"Dell 입력도 함께 전환",target:nil,action:nil)
    private let follow = NSButton(checkboxWithTitle:"모니터에서 입력을 바꾸면 화면 구성도 따라가기",target:nil,action:nil)
    private let command = NSButton(checkboxWithTitle:"⌘ ↔ Ctrl 단축키 자동 변환",target:nil,action:nil)
    private let caps = NSButton(checkboxWithTitle:"Caps Lock으로 한영 전환",target:nil,action:nil)
    private let reconnect = NSButton(checkboxWithTitle:"연결이 끊기면 다시 연결",target:nil,action:nil)
    private var known: [NetworkPeer] = []
    private var manual: [NetworkPeer] = []
    private var menuPeers: [NetworkPeer] = []
    private var selectedMode: DesktopProfile
    private var pendingStart = false
    private var modeWasChosen = false
    private static let modes: [DesktopProfile] = [.laptop,.external,.independent]

    init(controller: ShareController) {
        self.controller = controller; selectedMode = controller.isClamshellMode ? .external : controller.desktopProfile
        super.init(frame:.zero)
        let scroll = NSScrollView(frame:bounds)
        scroll.autoresizingMask = [.width,.height]; scroll.hasVerticalScroller = true; scroll.drawsBackground = false
        addSubview(scroll)
        root.orientation = .vertical; root.alignment = .leading; root.spacing = 12
        root.edgeInsets = NSEdgeInsets(top:24,left:24,bottom:24,right:24)
        root.translatesAutoresizingMaskIntoConstraints = false
        scroll.documentView = root
        root.widthAnchor.constraint(equalTo:scroll.contentView.widthAnchor).isActive = true
        let title = label("Mac ↔ Windows",size:25,weight:.bold)
        root.addArrangedSubview(title)
        let subtitle = label("화면을 고르면, 양쪽 키보드와 마우스를 함께 쓸 수 있습니다.",size:13)
        subtitle.textColor = .secondaryLabelColor; root.addArrangedSubview(subtitle)

        peers.target = self; peers.action = #selector(selectPeer); peers.setAccessibilityLabel("Windows PC")
        peers.widthAnchor.constraint(greaterThanOrEqualToConstant:390).isActive = true
        disconnect.target = self; disconnect.action = #selector(disconnectPeer)
        let search = NSButton(title:"다시 찾기",target:self,action:#selector(searchPeers))
        let address = NSButton(title:"주소로 연결",target:self,action:#selector(addAddress))
        addCard("연결할 Windows PC",[row(peers,search,address),connection])

        mode.target = self; mode.action = #selector(selectDesktopMode)
        mode.setAccessibilityLabel("Dell 화면 사용 방식")
        for i in 0..<3 {mode.setWidth(208,forSegment:i)}
        detail.font = .systemFont(ofSize:13)
        diagram.heightAnchor.constraint(equalToConstant:156).isActive = true
        addCard("화면 사용 방식",[mode,diagram,detail,displayNote])
        diagram.widthAnchor.constraint(equalTo:root.widthAnchor,constant:-80).isActive = true
        displayNote.font = .systemFont(ofSize:11);displayNote.textColor = .secondaryLabelColor

        state.font = .systemFont(ofSize:14,weight:.semibold)
        startButton.target = self; startButton.action = #selector(startSharing)
        startButton.bezelStyle = .rounded; startButton.controlSize = .large; startButton.keyEquivalent = "\r"
        addCard("입력 공유",[state,row(startButton,disconnect),shortcutNote])
        shortcutNote.font = .systemFont(ofSize:11);shortcutNote.textColor = .secondaryLabelColor

        advancedButton.bezelStyle = .inline; advancedButton.target = self; advancedButton.action = #selector(toggleAdvanced)
        root.addArrangedSubview(advancedButton)
        advanced.orientation = .vertical; advanced.alignment = .leading; advanced.spacing = 12; advanced.isHidden = true
        macInput.addItems(withTitles:["HDMI 1","HDMI 2"])
        macInput.target = self; macInput.action = #selector(changeInput)
        advanced.addArrangedSubview(topology)
        advanced.addArrangedSubview(row(label("Dell 연결: Windows DP · Mac",size:12),macInput))
        for option in [automatic,follow] {option.target = self; option.action = #selector(changeDisplayOptions);advanced.addArrangedSubview(option)}
        let manualNote = label("자동 전환을 끄면 Dell 모니터에서 DP / Mac HDMI 입력을 직접 선택하세요.",size:11)
        manualNote.textColor = .secondaryLabelColor; advanced.addArrangedSubview(manualNote)
        for option in [command,caps,reconnect] {option.target = self; option.action = #selector(changeKeyboardOptions);advanced.addArrangedSubview(option)}
        root.addArrangedSubview(advanced)
        advanced.widthAnchor.constraint(equalTo:root.widthAnchor,constant:-48).isActive = true
        let restore = NSButton(title:"Windows 듀얼 화면으로 복구",target:self,action:#selector(restoreWindows))
        root.addArrangedSubview(restore)
        let recovery = label("입력 복귀: Mac ⌃⌥Esc · Windows Ctrl+Alt+Esc\nWindows 화면 복구: Ctrl+Alt+Shift+F12",size:11)
        recovery.textColor = .secondaryLabelColor; root.addArrangedSubview(recovery)
        if let data = controller.settings.data(forKey:"manualNetworkPeers"), let saved = try? JSONDecoder().decode([NetworkPeer].self,from:data) {
            manual = saved.filter(ShareController.isValidNetworkPeer)
        }
        mode.selectedSegment = Self.modes.firstIndex(of:selectedMode) ?? 0
        if !controller.isPreview {
            _ = NetworkTransport.startDiscovery { [weak self] found in self?.known = found; self?.rebuildPeers() }
        }
        rebuildPeers(); refresh()
    }
    required init?(coder:NSCoder) {fatalError()}
    override func draw(_ dirtyRect:NSRect) {NSColor.windowBackgroundColor.setFill();NSBezierPath(rect:bounds).fill()}
    private func label(_ text:String,size:CGFloat,weight:NSFont.Weight = .regular) -> NSTextField {
        let field = NSTextField(wrappingLabelWithString:text);field.font = .systemFont(ofSize:size,weight:weight);return field
    }
    private func row(_ views:NSView...) -> NSStackView {
        let stack = NSStackView(views:views);stack.orientation = .horizontal;stack.alignment = .centerY;stack.spacing = 10;return stack
    }
    private func addCard(_ title:String,_ views:[NSView]) {
        let card = NSStackView(views:[label(title,size:14,weight:.semibold)]+views)
        card.orientation = .vertical;card.alignment = .leading;card.spacing = 12
        card.edgeInsets = NSEdgeInsets(top:16,left:16,bottom:16,right:16)
        card.wantsLayer = true;card.layer?.cornerRadius = 12;card.layer?.backgroundColor = NSColor.controlBackgroundColor.cgColor
        root.addArrangedSubview(card);card.widthAnchor.constraint(equalTo:root.widthAnchor,constant:-48).isActive = true
        for view in views where view is NSTextField {view.widthAnchor.constraint(equalTo:card.widthAnchor,constant:-32).isActive = true}
    }
    private func rebuildPeers() {
        var candidates = known + manual
        if let current = controller.selectedPeer {candidates.append(current)}
        menuPeers = NetworkPeer.desktopPeers(candidates.filter(ShareController.isValidNetworkPeer))
        peers.removeAllItems();peers.addItems(withTitles:menuPeers.isEmpty ? ["Windows PC를 찾는 중…"] : menuPeers.map { peer in menuPeers.filter {$0.name == peer.name}.count > 1 ? peer.label : peer.name })
        if let current = controller.selectedPeer, let index = NetworkPeer.selectedIndex(in:menuPeers,matching:current) {peers.selectItem(at:index)}
        else if !controller.enabled, let first = menuPeers.first {controller.selectedPeer = first}
        refresh()
    }
    func addAdvancedControls(_ views:[NSView]) { for view in views { advanced.addArrangedSubview(view) } }
    func refresh() {
        peers.isEnabled = !controller.enabled
        disconnect.isEnabled = controller.enabled && !controller.applyingProfile
        disconnect.isHidden = !controller.enabled || controller.ready
        disconnect.title = "연결 취소"
        if controller.hasConfiguredDesktop && !modeWasChosen {selectedMode = controller.desktopProfile}
        if controller.desktopProfile == selectedMode && !controller.applyingProfile {modeWasChosen = false}
        mode.selectedSegment = Self.modes.firstIndex(of:selectedMode) ?? 0
        mode.isEnabled = !controller.applyingProfile
        macInput.selectItem(at:controller.macInputSource == 0x12 ? 1 : 0)
        automatic.state = controller.switchMonitorInput ? .on : .off
        follow.state = controller.followMonitorInput ? .on : .off
        command.state = controller.commandAsControl ? .on : .off;caps.state = controller.capsAsLanguage ? .on : .off
        reconnect.state = controller.autoReconnect ? .on : .off
        connection.stringValue = controller.ready ? "● PC 연결됨 · \(controller.targetDisplayName)" : (controller.lastFailureKind != nil ? "● 연결 끊김 · Windows 실행 창을 확인하세요" : (controller.enabled ? "PC에 연결 중…" : "Windows에서 입력 공유 앱을 실행해 두세요."))
        connection.textColor = controller.ready ? .systemGreen : .secondaryLabelColor
        state.stringValue = controller.desktopSummary
        state.textColor = controller.desktopInputReady ? .systemGreen : (controller.desktopIssue == nil ? .labelColor : .systemOrange)
        switch selectedMode {
        case .laptop: detail.stringValue = "Windows: LG + Dell  ·  Mac: 맥북 화면\n커서 이동: Dell 아래 ↔ 맥북 위"
        case .external: detail.stringValue = "Windows: 왼쪽 LG  ·  Mac: 정면 Dell\n커서 이동: LG 오른쪽 ↔ Dell 왼쪽. 맥북을 열거나 닫아도 배치를 맞춥니다."
        case .independent: detail.stringValue = "Windows에서 LG와 Dell을 모두 사용합니다. Mac과의 입력 공유는 끕니다."
        }
        diagram.configure(profile:selectedMode,hasBuiltin:controller.screens.contains(where:{$0.builtin == true}))
        displayNote.stringValue = controller.ready && controller.desktopProfile == selectedMode && controller.hasConfiguredDesktop
            ? "지금 사용 중인 화면 구성입니다."
            : "화면 구성을 바꿀 때 모니터가 잠깐 꺼졌다 켜질 수 있습니다."
        shortcutNote.stringValue = controller.commandAsControl ? "단축키 자동 변환 켜짐 · ⌘ ↔ Ctrl · ⌘Tab ↔ Alt+Tab" : "단축키 자동 변환 꺼짐 · 추가 설정에서 변경할 수 있습니다."
        let same = controller.hasConfiguredDesktop && controller.desktopProfile == selectedMode
        if controller.applyingProfile {startButton.title = "화면 전환 중…"}
        else if !controller.hasPermission {startButton.title = "입력 제어 권한 허용"}
        else if !controller.ready {
            startButton.title = controller.lastFailureKind != nil ? "다시 연결" : (controller.enabled ? "연결 중…" : "공유 시작")
        }
        else if same && controller.desktopInputReady {startButton.title = "입력 공유 중지"}
        else {startButton.title = selectedMode == .independent ? "Windows 듀얼로 전환" : "이 화면 구성 사용"}
        startButton.isEnabled = !controller.applyingProfile && !(controller.enabled && !controller.ready && controller.lastFailureKind == nil) && (!menuPeers.isEmpty || controller.selectedPeer != nil || controller.isPreview)
        let count = controller.remoteMonitors.count
        topology.stringValue = controller.ready ? "현재 Windows 화면 \(count)개 · Mac 화면 \(controller.screens.count)개\nDell의 Mac 입력: HDMI \(controller.macInputSource == 0x11 ? 1 : 2) · \(controller.switchMonitorInput ? "자동 전환" : "모니터에서 직접 선택")" : (controller.lastFailureKind == nil ? "연결 후 실제 화면 상태가 표시됩니다." : controller.status)
        topology.textColor = .secondaryLabelColor
        if controller.lastFailureKind != nil {pendingStart = false}
        if pendingStart && controller.ready && !controller.applyingProfile {
            pendingStart = false
            DispatchQueue.main.async { [weak self] in guard let self else{return};self.controller.applyDesktopProfile(self.selectedMode) }
        }
    }
    @objc private func selectPeer() {
        let i = peers.indexOfSelectedItem;guard menuPeers.indices.contains(i),!controller.enabled else{return}
        controller.selectedDevice = nil;controller.selectedPeer = menuPeers[i];refresh()
    }
    @objc private func searchPeers() {NetworkTransport.refreshDiscovery();known = NetworkTransport.currentPeers();rebuildPeers()}
    @objc private func selectDesktopMode() {modeWasChosen = true;selectedMode = Self.modes[max(0,mode.selectedSegment)];refresh()}
    @objc private func startSharing() {
        guard !controller.isPreview else{return}
        if !controller.hasPermission {controller.requestPermission();return}
        if controller.desktopInputReady && controller.desktopProfile == selectedMode {controller.stop();refresh();return}
        if controller.ready {controller.applyDesktopProfile(selectedMode)}
        else {pendingStart = true;controller.retryDesktopConnection()}
        refresh()
    }
    @objc private func disconnectPeer() {pendingStart = false;controller.stop();refresh()}
    @objc private func changeInput() {controller.setMacInput(macInput.indexOfSelectedItem == 1 ? 0x12 : 0x11);refresh()}
    @objc private func changeDisplayOptions() {controller.configureDesktopOptions(switchInput:automatic.state == .on,followInput:follow.state == .on);refresh()}
    @objc private func changeKeyboardOptions() {controller.commandAsControl = command.state == .on;controller.capsAsLanguage = caps.state == .on;controller.autoReconnect = reconnect.state == .on;refresh()}
    @objc private func restoreWindows() {controller.restoreWindowsDesktop()}
    @objc private func toggleAdvanced() {advanced.isHidden.toggle();advancedButton.title = advanced.isHidden ? "추가 설정 ▸" : "추가 설정 ▾"}
    @objc private func addAddress() {
        let alert = NSAlert();alert.messageText = "Windows PC 주소"
        alert.informativeText = "자동으로 찾지 못한 경우에만 PC의 IP 주소를 입력하세요."
        let input = NSTextField(frame:NSRect(x:0,y:0,width:300,height:24));input.placeholderString = "예: 192.168.0.129"
        alert.accessoryView = input;alert.addButton(withTitle:"추가");alert.addButton(withTitle:"취소")
        guard alert.runModal() == .alertFirstButtonReturn else{return}
        let parts = input.stringValue.trimmingCharacters(in:.whitespacesAndNewlines).split(separator:":",maxSplits:1).map(String.init)
        guard let host = parts.first else{return}
        let port = parts.count == 2 ? UInt16(parts[1]) ?? 0 : 49200
        let peer = NetworkPeer(id:"host:\(host):\(port)",name:"Windows PC",endpoint:.hostPort(host:host,port:port))
        guard port != 0,ShareController.isValidNetworkPeer(peer) else{return}
        manual.removeAll {$0.endpoint == peer.endpoint};manual.append(peer)
        controller.settings.set(try? JSONEncoder().encode(manual),forKey:"manualNetworkPeers")
        controller.selectedPeer = peer;controller.selectedDevice = nil;rebuildPeers()
    }
}

private final class DesktopColumn: NSStackView { override var isFlipped: Bool { true } }
