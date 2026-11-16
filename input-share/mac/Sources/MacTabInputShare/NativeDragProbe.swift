import AppKit
import InputShareCore

/// Deliberately separate from ShareController: no network, display changes, or
/// clipboard writes. G0 first verifies AppKit's real external drag contract.
final class NativeDragProbe: NSObject, NSApplicationDelegate, NSDraggingSource {
    private var window: NSWindow!
    private var receiver: ProbeDropView!
    private let status = NSTextField(wrappingLabelWithString: "Finder에서 작은 파일이나 폴더를 아래 영역으로 드래그하세요.")
    private let handoff = NSButton(checkboxWithTitle: "버튼을 유지한 로컬 세션 인계 실험", target: nil, action: nil)
    private var captured: ([URL], NSImage, NSPoint)?
    private var pending = false
    private var session: NSDraggingSession?

    static func run() {
        let app = NSApplication.shared
        app.setActivationPolicy(.regular)
        let probe = NativeDragProbe()
        app.delegate = probe
        withExtendedLifetime(probe) { app.run() }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let panel = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 570, height: 350),
                            styleMask: [.titled, .closable, .nonactivatingPanel], backing: .buffered, defer: false)
        panel.hidesOnDeactivate = false
        panel.level = .floating
        panel.collectionBehavior = [.canJoinAllSpaces, .canJoinAllApplications, .stationary]
        window = panel
        window.title = "Input Share · G0 native drag probe"
        window.isReleasedWhenClosed = false
        let root = NSStackView(); root.orientation = .vertical; root.alignment = .leading; root.spacing = 16
        root.translatesAutoresizingMaskIntoConstraints = false
        window.contentView!.addSubview(root)
        NSLayoutConstraint.activate([
            root.leadingAnchor.constraint(equalTo: window.contentView!.leadingAnchor, constant: 20),
            root.trailingAnchor.constraint(equalTo: window.contentView!.trailingAnchor, constant: -20),
            root.topAnchor.constraint(equalTo: window.contentView!.topAnchor, constant: 20)
        ])
        status.font = .systemFont(ofSize: 13); root.addArrangedSubview(status)
        root.addArrangedSubview(handoff)
        root.addArrangedSubview(NSButton(title:"Finder 검증 폴더 열기",target:self,action:#selector(openFixtures)))
        receiver = ProbeDropView()
        receiver.onCapture = { [weak self] info in self?.capture(info) ?? [] }
        receiver.onExit = { [weak self] in self?.resumeIfReady() }
        root.addArrangedSubview(receiver)
        receiver.widthAnchor.constraint(equalTo: root.widthAnchor).isActive = true
        receiver.heightAnchor.constraint(equalToConstant: 130).isActive = true
        let note = NSTextField(wrappingLabelWithString: "복사 전용 실험입니다. 원본·일반 클립보드·화면 구성은 바꾸지 않습니다. 이 로컬 검사는 Mac↔Windows G0 통과를 뜻하지 않습니다.")
        note.textColor = .secondaryLabelColor; root.addArrangedSubview(note)
        window.center(); window.makeKeyAndOrderFront(nil); NSApp.activate(ignoringOtherApps: true)
    }

    @objc private func openFixtures() {
        let args = CommandLine.arguments
        let root: URL
        if let index = args.firstIndex(of:"--probe-folder"), args.indices.contains(index+1) {
            root = URL(fileURLWithPath:args[index+1],isDirectory:true)
        } else {
            root = FileManager.default.temporaryDirectory.appendingPathComponent("mactab-g0-"+UUID().uuidString,isDirectory:true)
        }
        do {
            for name in ["source","destination"] { try FileManager.default.createDirectory(at:root.appendingPathComponent(name),withIntermediateDirectories:true) }
            let file = root.appendingPathComponent("source/input-share-g0.txt")
            if !FileManager.default.fileExists(atPath:file.path) { try Data("Input Share G0 fixture\n".utf8).write(to:file,options:.withoutOverwriting) }
            NSWorkspace.shared.open(root.appendingPathComponent("source"))
            NSRunningApplication.runningApplications(withBundleIdentifier:"com.apple.finder").first?.activate(options:[.activateIgnoringOtherApps])
        } catch { report("G0 fixture preparation failed") }
    }

    private func capture(_ info: NSDraggingInfo) -> NSDragOperation {
        guard session == nil, !pending, info.draggingSourceOperationMask.contains(.copy),
              let urls = info.draggingPasteboard.readObjects(forClasses: [NSURL.self],
                   options: [.urlReadingFileURLsOnly: true]) as? [URL], !urls.isEmpty else { return [] }
        // Deprecated but public AppKit access. Never substitute a generic image
        // and count it as image continuity if the real source image is absent.
        guard let image = info.draggedImage, image.size.width > 0, image.size.height > 0 else {
            report("G0-A incomplete: source drag image unavailable; roots=\(urls.count)")
            return []
        }
        let p = info.draggingLocation, origin = info.draggedImageLocation
        let hotspot = NSPoint(x: p.x - origin.x, y: image.size.height - (p.y - origin.y))
        report("G0-A captured: roots=\(urls.count), size=\(Int(image.size.width))×\(Int(image.size.height)) Lu, hotspot=(\(Int(hotspot.x)),\(Int(hotspot.y)))")
        captured = (urls, image, hotspot)
        if handoff.state == .on {
            pending = true
            // Cancel the external source without a mouse-up, which could drop
            // into the source application. This event is not ordinary input.
            DispatchQueue.main.async {
                for down in [true, false] {
                    let e = CGEvent(keyboardEventSource: nil, virtualKey: 53, keyDown: down)
                    e?.setIntegerValueField(.eventSourceUserData, value: MacInputInjector.injectedUserData)
                    e?.post(tap: .cghidEventTap)
                }
                // Exit is expected from the cancelled native session. There is
                // no timer-based assumption that cancellation succeeded.
            }
        }
        return .copy
    }

    private func resumeIfReady() {
        guard pending, let (urls, image, hotspot) = captured else { return }
        pending = false
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            guard NSEvent.pressedMouseButtons & 1 != 0 else {
                self.report("G0-B cancelled: physical button already released"); return
            }
            let location = self.window.convertPoint(fromScreen: NSEvent.mouseLocation)
            guard let event = NSEvent.mouseEvent(with: .leftMouseDown, location: location,
                  modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime,
                  windowNumber: self.window.windowNumber, context: nil, eventNumber: 0, clickCount: 1, pressure: 1) else { return }
            let anchor = self.receiver.convert(location, from: nil)
            let items = urls.enumerated().map { index, url -> NSDraggingItem in
                let item = NSDraggingItem(pasteboardWriter: url as NSURL)
                let frame = NSRect(x: anchor.x - hotspot.x,
                                   y: anchor.y - (image.size.height - hotspot.y),
                                   width: image.size.width, height: image.size.height)
                item.setDraggingFrame(frame, contents: index == 0 ? image : nil)
                return item
            }
            self.session = self.receiver.beginDraggingSession(with: items, event: event, source: self)
            self.session?.animatesToStartingPositionsOnCancelOrFail = false
            self.session?.draggingFormation = .none
            self.report("G0-B outgoing native session started; release once over a Finder folder")
        }
    }

    func draggingSession(_ session: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation { .copy }
    func ignoreModifierKeys(for session: NSDraggingSession) -> Bool { true }
    func draggingSession(_ session: NSDraggingSession, endedAt screenPoint: NSPoint, operation: NSDragOperation) {
        self.session = nil; captured = nil
        report("G0-B ended: acceptedCopy=\(operation.contains(.copy)), buttonHeld=\(NSEvent.pressedMouseButtons & 1 != 0)")
    }
    private func report(_ message: String) { status.stringValue = message; print(message); fflush(stdout) }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

private final class ProbeDropView: NSView {
    var onCapture: ((NSDraggingInfo) -> NSDragOperation)?
    var onExit: (() -> Void)?
    override init(frame: NSRect) {
        super.init(frame: frame)
        registerForDraggedTypes([.fileURL])
        wantsLayer = true; layer?.backgroundColor = NSColor.controlAccentColor.withAlphaComponent(0.12).cgColor
        layer?.cornerRadius = 12
        let label = NSTextField(labelWithString: "Finder 파일 드래그 수집 영역")
        label.translatesAutoresizingMaskIntoConstraints = false; addSubview(label)
        NSLayoutConstraint.activate([label.centerXAnchor.constraint(equalTo: centerXAnchor), label.centerYAnchor.constraint(equalTo: centerYAnchor)])
    }
    required init?(coder: NSCoder) { fatalError() }
    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation { onCapture?(sender) ?? [] }
    override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation { .copy }
    // Leaving a destination is not proof that the original session ended.
    override func draggingExited(_ sender: NSDraggingInfo?) {}
    override func draggingEnded(_ sender: NSDraggingInfo) { onExit?() }
    override func prepareForDragOperation(_ sender: NSDraggingInfo) -> Bool { false }
}
