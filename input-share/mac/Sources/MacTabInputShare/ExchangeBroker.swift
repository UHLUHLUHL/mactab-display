import AppKit
import ImageIO
import Network
import UniformTypeIdentifiers

/// Native clipboard reads and writes use one serial worker. A slow external
/// pasteboard provider must not block the input tap or heartbeat on main.
/// The Go helper is bundled and needs no installed runtime.
final class ExchangeBroker {
    static var peerID: String {
        let defaults = UserDefaults(suiteName: "com.androidmac.mactab.desktop-inputshare.settings")!
        if let id = defaults.string(forKey: "exchangePeerID") { return id }
        let id = UUID().uuidString; defaults.set(id, forKey: "exchangePeerID"); return id
    }
    var onUpdate: (() -> Void)?
    private(set) var status = "클립보드·파일 공유 대기"
    private(set) var isTransferring = false
    var hasPendingOperation: Bool { isTransferring || pendingPaste || !pendingNativeJobs.isEmpty }
    private var process: Process?
    private var input: FileHandle?
    private var output: FileHandle?
    private var timer: Timer?
    private let io = DispatchQueue(label: "mactab.exchange.ipc", qos: .utility)
    private let work = DispatchQueue(label: "mactab.exchange.clipboard", qos: .utility)
    private var ipcBuffer = Data()
    private var generation = 0
    private var seenChange = -1
    private var remoteAppliedChange = -1
    private var remoteAppliedOffer = ""
    private var enabled = false
    private var pendingPaste = false
    private var pendingGeneration = -1
    private var swallowedV = false
    private var captureInFlight = false
    private var refreshRequested = false
    private var workerChange = -1
    private var workerPayload: [String:Any]?
    private let cancellationLock = NSLock()
    private var cancellationGeneration = 0
    private var activeJobs = Set<String>()
    private var pendingNativeJobs = Set<String>()
    private var cancelledJobs = Set<String>()
    private var root: URL {
        FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("MacTabDesktopExchange/clipboard", isDirectory: true)
    }

    func start(hello: [String: Any], endpoint: NWEndpoint, fingerprint: String, enabled: Bool) {
        stop()
        guard DesktopBuild.standalone,
              let session = hello["exchangeSession"] as? String,
              let token = hello["exchangeToken"] as? String,
              let remoteID = hello["deviceId"] as? String,
              case .hostPort(let host, let port) = endpoint else {
            update("상대 에이전트가 파일 교환을 지원하지 않습니다"); return
        }
        let helper = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/mactab-exchange")
        guard FileManager.default.isExecutableFile(atPath: helper.path) else {
            update("파일 교환 도우미가 포함된 독립 앱으로 실행하세요"); return
        }
        let child = Process(), stdinPipe = Pipe(), stdoutPipe = Pipe()
        child.executableURL = helper; child.arguments = ["--exchange-bridge"]
        child.standardInput = stdinPipe; child.standardOutput = stdoutPipe
        child.standardError = FileHandle.nullDevice
        do { try child.run() } catch { update("파일 교환 도우미를 실행하지 못했습니다"); return }
        self.process = child; input = stdinPipe.fileHandleForWriting; output = stdoutPipe.fileHandleForReading
        let g = generation
        output?.readabilityHandler = { [weak self] handle in
            let data = handle.availableData
            self?.io.async { [weak self] in self?.read(data, generation: g) }
        }
        child.terminationHandler = { [weak self] _ in
            DispatchQueue.main.async { [weak self] in
                guard let self, self.generation == g else { return }
                self.pendingPaste = false; self.isTransferring = false
                self.update("파일 교환 연결이 종료됐습니다")
            }
        }
        self.enabled = enabled; seenChange = -1
        work.async { self.workerChange = -1; self.workerPayload = nil }
        send(["type": "connect", "host": String(describing: host), "port": port.rawValue,
              "fingerprint": fingerprint, "session": session, "token": token,
              "localId": Self.peerID, "peerId": remoteID, "enabled": enabled])
        timer = Timer(timeInterval: 0.2, repeats: true) { [weak self] _ in self?.pollClipboard() }
        if let timer { RunLoop.main.add(timer, forMode: .common) }
        pollClipboard()
    }

    func setEnabled(_ value: Bool) {
        guard enabled != value else { return }
        enabled = value; pendingPaste = false
        send(["type": "settings", "enabled": value])
        if value { pollClipboard(force:true) }
    }
    func stop() {
        generation += 1; timer?.invalidate(); timer = nil
        cancellationLock.lock(); cancellationGeneration = generation; cancelledJobs.removeAll(); cancellationLock.unlock()
        activeJobs.removeAll(); pendingNativeJobs.removeAll(); refreshRequested = false; remoteAppliedChange = -1; remoteAppliedOffer = ""
        output?.readabilityHandler = nil; output = nil
        let oldInput = input; input = nil
        io.async { try? oldInput?.close() }
        if process?.isRunning == true { process?.terminate() }
        process = nil; pendingPaste = false; isTransferring = false; enabled = false
        // Reader-owned state is reset on its own serial queue.
        io.async { [weak self] in self?.ipcBuffer.removeAll() }
    }
    func leaving() {
        guard enabled else { return }
        send(["type":"clipboard.refresh"])
        pollClipboard(force:true)
    }
    func entering() {
        guard enabled else { return }
        pendingPaste = true; pendingGeneration = seenChange
        send(["type":"entering"])
    }
    func cancel() {
        cancellationLock.lock(); cancelledJobs.formUnion(activeJobs); cancelledJobs.formUnion(pendingNativeJobs); cancellationLock.unlock()
        pendingPaste = false; send(["type":"cancel"])
    }
    private func markCancelled(_ job: String) {
        cancellationLock.lock(); cancelledJobs.insert(job); cancellationLock.unlock()
    }
    private func permits(_ job: String, generation g: Int) -> Bool {
        cancellationLock.lock(); defer { cancellationLock.unlock() }
        return cancellationGeneration == g && !cancelledJobs.contains(job)
    }

    func handlePasteEvent(_ type: CGEventType, _ event: CGEvent) -> Bool {
        guard event.getIntegerValueField(.keyboardEventKeycode) == 9 else { return false }
        if swallowedV {
            if type == .keyUp { swallowedV = false }; return true
        }
        guard type == .keyDown, event.flags.contains(.maskCommand),
              event.flags.intersection([.maskAlternate,.maskControl,.maskShift]).isEmpty else { return false }
        if preparePaste() { swallowedV = true; return true }; return false
    }
    func preparePaste() -> Bool {
        guard enabled, process?.isRunning == true, pendingPaste else { return false }
        guard seenChange == pendingGeneration || pendingGeneration < 0 else {
            pendingPaste = false; pollClipboard(); return false
        }
        send(["type":"paste", "target": Self.pasteTarget()]); return true
    }
    private static func pasteTarget() -> UInt64 {
        guard let app = NSWorkspace.shared.frontmostApplication else { return 0 }
        let pid = app.processIdentifier
        let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String:Any]] ?? []
        let window = windows.first { ($0[kCGWindowOwnerPID as String] as? Int32) == pid && ($0[kCGWindowLayer as String] as? Int) == 0 }
        return UInt64(UInt32(bitPattern:pid)) << 32 | UInt64((window?[kCGWindowNumber as String] as? UInt32) ?? 0)
    }
    private func pollClipboard(force: Bool = false) {
        guard enabled, process?.isRunning == true else { return }
        if force { refreshRequested = true }
        guard !captureInFlight else { return }
        captureInFlight = true
        let forced = refreshRequested; refreshRequested = false
        let g = generation, directory = root
        work.async { [weak self] in
            guard let self else { return }
            autoreleasepool {
                let pb = NSPasteboard(name:.general), change = pb.changeCount
                var payload: [String:Any]?
                if change == self.workerChange {
                    if forced { payload = self.workerPayload }
                } else {
                    DispatchQueue.main.async {
                        guard self.generation == g else { return }
                        if self.seenChange >= 0 && self.seenChange != change { self.pendingPaste = false }
                        self.seenChange = change
                        self.send(["type":"clipboard.preparing", "generation":change])
                    }
                    payload = Self.captureClipboard(pb, generation:change, directory:directory)
                    if pb.changeCount == change {
                        self.workerChange = change; self.workerPayload = payload
                    } else { payload = nil }
                }
                let result = payload
                DispatchQueue.main.async {
                    self.captureInFlight = false
                    guard self.generation == g else { self.pollClipboard(); return }
                    if var result {
                        self.seenChange = change
                        if change == self.remoteAppliedChange {result["originOffer"] = self.remoteAppliedOffer}
                        self.send(["type":"clipboard.local", "clipboard":result])
                    }
                    if self.refreshRequested { self.pollClipboard(force:true) }
                }
            }
        }
    }
    private static func captureClipboard(_ pb: NSPasteboard, generation: Int, directory: URL) -> [String:Any] {
        var clip: [String:Any] = ["generation":generation,"kind":"unsupported"]
        let privateTypes = ["org.nspasteboard.ConcealedType", "org.nspasteboard.TransientType", "org.nspasteboard.AutoGeneratedType"]
        if privateTypes.contains(where:{ pb.types?.contains(NSPasteboard.PasteboardType($0)) == true }) { return clip }
        if let urls = pb.readObjects(forClasses:[NSURL.self],options:[.urlReadingFileURLsOnly:true]) as? [URL], !urls.isEmpty {
            if urls.count <= 256 { clip["kind"] = "files"; clip["paths"] = urls.map { ($0 as NSURL).filePathURL?.path ?? $0.path } }
            return clip
        }
        var data: Data?, kind = "unsupported"
        if let png = pb.data(forType:.png) { data = png; kind = "image" }
        else if let tiff = pb.data(forType:.tiff) { data = tiff; kind = "image" }
        else if let text = pb.string(forType:.string), text.utf8.count <= 4*1024*1024 { data = text.data(using:.utf8); kind = "text" }
        guard let source = data, source.count <= (kind == "image" ? 128 : 4)*1024*1024 else { return clip }
        let result = kind == "image" ? clipboardPNG(source) : source
        guard let result, result.count <= (kind == "image" ? 32 : 4)*1024*1024 else { return clip }
        let path = directory.appendingPathComponent(UUID().uuidString)
        do {
            try FileManager.default.createDirectory(at:directory,withIntermediateDirectories:true,attributes:[.posixPermissions:0o700])
            try result.write(to:path,options:.atomic)
            clip["kind"] = kind; clip["contentPath"] = path.path
        } catch {}
        return clip
    }
    static func checkClipboardWorker() {
        let semaphore = DispatchSemaphore(value:0)
        DispatchQueue(label:"mactab.exchange.clipboard-check").async {
            autoreleasepool {
                let pb = NSPasteboard(name:NSPasteboard.Name("mactab-test-" + UUID().uuidString))
                pb.clearContents()
                precondition(pb.writeObjects(["clipboard worker fixture" as NSString]))
                precondition(pb.string(forType:.string) == "clipboard worker fixture")
                pb.releaseGlobally(); semaphore.signal()
            }
        }
        precondition(semaphore.wait(timeout:.now()+5) == .success)
        print("PASS: isolated named pasteboard read/write on serial clipboard worker")
    }
    private static func clipboardPNG(_ data: Data) -> Data? {
        guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache:false] as CFDictionary),
              let properties = CGImageSourceCopyPropertiesAtIndex(source,0,nil) as? [CFString:Any],
              let width = properties[kCGImagePropertyPixelWidth] as? Int,
              let height = properties[kCGImagePropertyPixelHeight] as? Int,
              width > 0, height > 0, UInt64(width)*UInt64(height) <= 32*1024*1024 else { return nil }
        if CGImageSourceGetType(source) == UTType.png.identifier as CFString, data.count <= 32*1024*1024 { return data }
        guard let cgImage = CGImageSourceCreateImageAtIndex(source,0,nil) else { return nil }
        let encoded = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(encoded,UTType.png.identifier as CFString,1,nil) else { return nil }
        CGImageDestinationAddImage(dest,cgImage,nil)
        guard CGImageDestinationFinalize(dest), encoded.length <= 32*1024*1024 else { return nil }
        return encoded as Data
    }
    private func send(_ object: [String:Any]) {
        guard let input, let encoded = try? JSONSerialization.data(withJSONObject:object), encoded.count < 64*1024 else { return }
        var line = encoded; line.append(10)
        io.async { try? input.write(contentsOf:line) }
    }
    private func read(_ data: Data, generation g: Int) {
        guard !data.isEmpty else { return }
        ipcBuffer.append(data)
        while let end = ipcBuffer.firstIndex(of:10) {
            let line = ipcBuffer.prefix(upTo:end); ipcBuffer.removeSubrange(...end)
            guard line.count < 64*1024, let message = try? JSONSerialization.jsonObject(with:line) as? [String:Any] else { continue }
            DispatchQueue.main.async { [weak self] in
                guard let self, self.generation == g else { return }; self.receive(message)
            }
        }
        if ipcBuffer.count > 64*1024 { ipcBuffer.removeAll() }
    }
    private func receive(_ message: [String:Any]) {
        if message["type"] as? String == "clipboard.cancelled" {
            let job = message["jobId"] as? String ?? ""
            if let key = job.isEmpty ? message["request"] as? String : job { markCancelled(key) }
            return
        }
        if message["type"] as? String == "clipboard.ready", let ready = message["ready"] as? [String:Any], let request = message["request"] as? String {
            apply(ready, request:request); return
        }
        guard message["type"] as? String == "status", let state = message["state"] as? String else { return }
        let job = message["jobId"] as? String ?? ""
        if state == "cancelled" { markCancelled(job) }
        if ["preparing","progress"].contains(state), !job.isEmpty { if !permits(job,generation:generation) {return}; activeJobs.insert(job) }
        if ["complete","ready_without_paste","failed","cancelled"].contains(state) {activeJobs.remove(job)}
        switch state {
        case "paste_pending":pendingPaste = true; pendingGeneration = seenChange
        case "connected": update("클립보드·파일 공유 연결됨")
        case "clipboard_unavailable":pendingPaste = false; update("상대 클립보드를 준비하지 못했습니다. 원본 앱에서 다시 복사하세요.")
        case "progress":isTransferring = true; update("파일 전송 중 · \(ByteCountFormatter.string(fromByteCount:Int64(clamping:(message["bytes"] as? NSNumber)?.uint64Value ?? 0),countStyle:.file)) · 취소 가능")
        case "preparing":isTransferring = true; update("파일 준비 중… · 취소 가능")
        case "complete":isTransferring = false; update("파일·클립보드 데이터 전달 완료")
        case "ready_without_paste":isTransferring = false; pendingPaste = false; update("준비 완료 · 대상 창이나 클립보드가 바뀌어 자동 붙여넣기를 멈췄습니다")
        case "cancelled":isTransferring = false; pendingPaste = false; update("파일 전송 취소됨")
        case "disconnected":activeJobs.removeAll(); isTransferring = false; pendingPaste = false; update("파일 교환 연결이 종료됐습니다")
        case "failed", "connection_failed":isTransferring = false; pendingPaste = false; update("파일 교환 실패 · 원본은 보존됐습니다")
        case "unsupported_selection", "invalid_selection":update("지원하지 않는 파일·이름·링크가 선택되어 공유하지 않았습니다")
        default:break
        }
        isTransferring = !activeJobs.isEmpty
    }
    private func apply(_ ready: [String:Any], request: String) {
        let expected = (ready["expectedGeneration"] as? NSNumber)?.intValue ?? -1
        let target = (ready["pasteTarget"] as? NSNumber)?.uint64Value ?? 0
        let kind = ready["kind"] as? String ?? ""
        let job = ready["jobId"] as? String ?? ""
        let operation = job.isEmpty ? request : job
        pendingNativeJobs.insert(operation)
        let g = generation
        work.async { [weak self] in
            guard let self else { return }
            var data: Data?, urls: [URL] = []
            if kind == "files", let paths = ready["paths"] as? [String] {
                urls = paths.map { URL(fileURLWithPath:$0) }
                if !urls.allSatisfy({ FileManager.default.fileExists(atPath:$0.path) }) { urls = [] }
            } else if let path = ready["contentPath"] as? String {
                let url = URL(fileURLWithPath:path)
                let size = (try? url.resourceValues(forKeys:[.fileSizeKey]))?.fileSize ?? Int.max
                if size <= (kind == "image" ? 32 : 4)*1024*1024 { data = try? Data(contentsOf:url) }
                if kind == "image", let value = data { data = Self.clipboardPNG(value) }
            }
            let capturedData = data, capturedURLs = urls
            DispatchQueue.main.async {
                guard self.generation == g else { return }
                let permitted = (self.enabled || !job.isEmpty) && self.permits(operation,generation:g) && (target == 0 || target == Self.pasteTarget())
                self.work.async {
                    let pb = NSPasteboard(name:.general)
                    var success = permitted && self.permits(operation,generation:g) && pb.changeCount == expected
                    if success && kind != "replay" {
                        let objects: [NSPasteboardWriting]
                        if kind == "files" { objects = capturedURLs.map { $0 as NSURL }; if objects.isEmpty {success=false} }
                        else if let value = capturedData, kind == "text", let text = String(data:value,encoding:.utf8) {objects=[text as NSString]}
                        else if let value = capturedData, kind == "image" {let item=NSPasteboardItem();item.setData(value,forType:.png);objects=[item]}
                        else {objects=[];success=false}
                        if success {pb.clearContents();success=pb.writeObjects(objects);self.workerChange = -1;self.workerPayload = nil}
                    }
                    let result = success, actual = pb.changeCount
                    DispatchQueue.main.async {
                        guard self.generation == g else {return}
                        self.pendingNativeJobs.remove(operation)
                        if result {
                            self.seenChange=actual;self.pendingPaste=false
                            if kind != "replay" {self.remoteAppliedChange=actual;self.remoteAppliedOffer=ready["offerId"] as? String ?? ""}
                            if target != 0 && target == Self.pasteTarget() && self.permits(operation,generation:g) {Self.replayPaste(target:target)}
                        }
                        self.send(["type":"clipboard.applied","request":request,"success":result,"generation":actual])
                    }
                }
            }
        }
    }
    private static func replayPaste(target: UInt64) {
        guard target != 0, target == pasteTarget() else { return }
        for down in [true,false] {
            let e = CGEvent(keyboardEventSource:nil,virtualKey:9,keyDown:down)
            e?.flags = .maskCommand; e?.setIntegerValueField(.eventSourceUserData,value:MacInputInjector.injectedUserData)
            e?.post(tap:.cghidEventTap)
        }
    }
    private func update(_ text: String) { status = text; onUpdate?() }
}
