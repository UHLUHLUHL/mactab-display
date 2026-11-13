import AppKit
import InputShareCore

@main
enum Entry {
    static func main() {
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
    private var suppressInitialWindow = CommandLine.arguments.contains("--background")
    func applicationDidFinishLaunching(_ notification: Notification) {
        window = ShareWindow(controller:controller)
        window.window?.delegate = self
        controller.onUpdate = { [weak self] in
            guard let self else { return }
            if self.window.window?.isVisible == true { self.window.refresh() }
            self.hostBridge.publish()
        }
        hostBridge.publish(force: true)
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) { [weak self] in
            guard let self, !self.suppressInitialWindow else { return }
            self.showWindow()
        }
    }
    func application(_ application: NSApplication, open urls: [URL]) {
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
    @objc func showWindow() { suppressInitialWindow = false; window.refresh(); window.showWindow(nil); NSApp.activate(ignoringOtherApps:true) }
    @objc func returnToMac() { controller.returnToMac(reason:"Mac으로 돌아왔습니다") }
    @objc func stop() { controller.stop() }
    @objc func quit() { controller.stop(); hostBridge.markStopped(); NSApp.terminate(nil) }
    func applicationWillTerminate(_ notification: Notification) { controller.stop(); hostBridge.markStopped() }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender:NSApplication) -> Bool { false }
}

final class ShareWindow: NSWindowController {
    let controller: ShareController
    private let statusLabel = NSTextField(wrappingLabelWithString:"")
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
    private var discovered: [TabletDevice] = []
    private let canvas: ArrangementView

    init(controller:ShareController) {
        self.controller = controller; canvas = ArrangementView(controller:controller)
        let w = NSWindow(contentRect:NSRect(x:0,y:0,width:840,height:680),styleMask:[.titled,.closable,.miniaturizable,.resizable],backing:.buffered,defer:false)
        w.title = "MacTab 입력 공유"; w.minSize = NSSize(width:740,height:650); w.center(); w.isReleasedWhenClosed = false
        super.init(window:w)
        build(); refresh(); refreshDevices()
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
        title.font = .systemFont(ofSize:23,weight:.semibold); root.addArrangedSubview(title)
        let description = NSTextField(labelWithString:"갤럭시탭은 그대로 사용하고, 화면 끝에서 입력을 넘겨주세요.")
        description.textColor = .secondaryLabelColor; root.addArrangedSubview(description)

        devices.target = self; devices.action = #selector(selectDevice)
        devices.setAccessibilityLabel("연결할 갤럭시탭")
        let refresh = NSButton(title:"새로고침",target:self,action:#selector(refreshDevices))
        connectionButton.target = self; connectionButton.action = #selector(toggleConnection); connectionButton.bezelStyle = .rounded
        let devicesRow = row(devices,refresh,connectionButton); root.addArrangedSubview(devicesRow)
        devices.widthAnchor.constraint(greaterThanOrEqualToConstant:460).isActive = true
        statusLabel.font = .systemFont(ofSize:13,weight:.medium); root.addArrangedSubview(statusLabel)

        let layoutTitle = NSTextField(labelWithString:"기기 배치")
        layoutTitle.font = .systemFont(ofSize:15,weight:.semibold); root.addArrangedSubview(layoutTitle)
        canvas.translatesAutoresizingMaskIntoConstraints = false; root.addArrangedSubview(canvas)
        canvas.widthAnchor.constraint(equalTo:root.widthAnchor).isActive = true
        canvas.heightAnchor.constraint(equalToConstant:250).isActive = true
        side.target = self; side.action = #selector(changeSide); side.setAccessibilityLabel("갤럭시탭 방향")
        let hint = NSTextField(labelWithString:"갤탭을 드래그해 연결 위치를 조절하세요")
        hint.textColor = .secondaryLabelColor; hint.font = .systemFont(ofSize:11)
        root.addArrangedSubview(row(side,hint))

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
    }
    private func row(_ views:NSView...) -> NSStackView {
        let row = NSStackView(views:views); row.orientation = .horizontal; row.alignment = .centerY; row.spacing = 12
        return row
    }
    func refresh() {
        statusLabel.stringValue = controller.validLayout ? controller.status : "다른 Mac 화면과 겹칩니다. 갤탭을 바깥쪽 가장자리로 옮기세요."
        connectionButton.title = controller.enabled ? "중지" : "연결"
        permissionButton.isHidden = controller.hasPermission
        permissionButton.title = "입력 제어 권한 설정"
        devices.isEnabled = !controller.enabled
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
        ADBTransport.devices { [weak self] result in
            guard let self else { return }
            switch result {
            case .success(let list):
                self.discovered = list; self.devices.removeAllItems()
                self.devices.addItems(withTitles:list.isEmpty ? ["연결된 기기 없음 · 갤탭의 무선 디버깅 확인"] : list.map(\.label))
                let selected = list.firstIndex(where: { $0.serial == self.controller.selectedDevice?.serial }) ?? list.firstIndex(where: { $0.model.hasPrefix("SM_X") }) ?? 0
                if !list.isEmpty { self.devices.selectItem(at:selected); self.controller.selectedDevice = list[selected] }
                self.connectionButton.isEnabled = !list.isEmpty || self.controller.enabled
                self.controller.noteDiscovered(list)
                self.controller.autoConnectIfDiscovered(list)
            case .failure(let error): self.statusLabel.stringValue = error.localizedDescription
            }
        }
    }
    @objc private func selectDevice() {
        let index = devices.indexOfSelectedItem
        if discovered.indices.contains(index) { controller.selectedDevice = discovered[index] }
    }
    @objc private func toggleConnection() { if controller.enabled { controller.stop() } else { controller.start() }; refresh() }
    @objc private func permission() { controller.requestPermission() }
    @objc private func changeSide() {
        guard Edge.allCases.indices.contains(side.selectedSegment) else { return }
        var l = controller.layout; l.edge = Edge.allCases[side.selectedSegment]; l.offset = 0; controller.updateLayout(l)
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
    private var startCenter = Point(0,0)
    private var drawScale = 1.0
    private var origin = Point(0,0)
    override var isFlipped: Bool { true }
    init(controller:ShareController) {
        self.controller = controller; super.init(frame:.zero)
        setAccessibilityLabel("기기 배치. 갤럭시탭을 드래그하거나 아래 방향 버튼을 사용하세요.")
    }
    required init?(coder:NSCoder) { fatalError("init(coder:) has not been implemented") }
    override func draw(_ dirtyRect:NSRect) {
        NSColor.controlBackgroundColor.setFill(); NSBezierPath(roundedRect:bounds,xRadius:14,yRadius:14).fill()
        let all = controller.screens.map(\.bounds) + [controller.tabletRect]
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
        tile(controller.tabletRect,title:"Galaxy Tab",subtitle:controller.isRemote ? "조작 중" : "드래그해서 배치",symbol:"ipad.landscape",active:controller.isRemote,accent:true)
    }
    private func rect(_ r:Rect) -> NSRect { NSRect(x:(r.x-origin.x)*drawScale,y:(r.y-origin.y)*drawScale,width:r.width*drawScale,height:r.height*drawScale) }
    private func tile(_ r:Rect,title:String,subtitle:String,symbol:String,active:Bool,accent:Bool) {
        let box = rect(r).insetBy(dx:3,dy:3)
        let color = accent ? NSColor.controlAccentColor : NSColor.secondaryLabelColor
        color.withAlphaComponent(active ? 0.20 : 0.09).setFill()
        let path = NSBezierPath(roundedRect:box,xRadius:9,yRadius:9); path.fill()
        color.withAlphaComponent(active ? 0.9 : 0.35).setStroke(); path.lineWidth = active ? 2 : 1; path.stroke()
        if let icon = NSImage(systemSymbolName:symbol,accessibilityDescription:nil) {
            icon.draw(in:NSRect(x:box.midX-13,y:box.midY-35,width:26,height:22))
        }
        text(title,at:NSPoint(x:box.midX,y:box.midY-3),font:.systemFont(ofSize:13,weight:.semibold),color:.labelColor)
        if box.height > 80 { text(subtitle,at:NSPoint(x:box.midX,y:box.midY+19),font:.systemFont(ofSize:10),color:.secondaryLabelColor) }
    }
    private func text(_ string:String,at center:NSPoint,font:NSFont,color:NSColor) {
        let attrs:[NSAttributedString.Key:Any] = [.font:font,.foregroundColor:color]
        let size = string.size(withAttributes:attrs)
        string.draw(at:NSPoint(x:center.x-size.width/2,y:center.y-size.height/2),withAttributes:attrs)
    }
    override func mouseDown(with event:NSEvent) {
        let p = convert(event.locationInWindow,from:nil)
        if rect(controller.tabletRect).contains(p) { dragOrigin = p; startCenter = controller.tabletRect.center; controller.returnToMac() }
        else if let s = controller.screens.first(where:{ rect($0.bounds).contains(p) }) {
            var l = controller.layout; l.displayID = s.id; l.offset = 0; controller.updateLayout(l)
        }
    }
    override func mouseDragged(with event:NSEvent) {
        guard let from = dragOrigin else { return }
        let p = convert(event.locationInWindow,from:nil)
        let center = Point(startCenter.x+(p.x-from.x)/drawScale,startCenter.y+(p.y-from.y)/drawScale)
        var best: (Double,Layout)?
        for screen in controller.screens {
            for edge in Edge.allCases {
                var l = controller.layout; l.displayID = screen.id; l.edge = edge
                let mac = screen.bounds
                let horizontal = edge == .left || edge == .right
                l.offset = horizontal ? (center.y-mac.center.y)/mac.height : (center.x-mac.center.x)/mac.width
                let centered = l.tabletRect(mac:mac,width:controller.tabletWidth,height:controller.tabletHeight)
                let limit = horizontal ? (mac.height+centered.height)/2/mac.height-0.08 : (mac.width+centered.width)/2/mac.width-0.08
                l.offset = min(limit,max(-limit,l.offset))
                let target = l.tabletRect(mac:mac,width:controller.tabletWidth,height:controller.tabletHeight).center
                let distance = hypot(target.x-center.x,target.y-center.y)
                if best == nil || distance < best!.0 { best = (distance,l) }
            }
        }
        if let best { controller.updateLayout(best.1) }
    }
    override func mouseUp(with event:NSEvent) { dragOrigin = nil; needsDisplay = true }
}
