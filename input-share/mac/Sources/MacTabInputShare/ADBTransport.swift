import Foundation
import Network
import Security

struct TabletDevice: Equatable {
    let serial: String
    let model: String
    var label: String { "\(model) · \(serial)" }
}

enum ShareError: LocalizedError {
    case message(String)
    var errorDescription: String? { if case .message(let s) = self { return s }; return nil }
}

/// Owns only its helper process and ADB forwarding rule. Never restarts the ADB server.
final class ADBTransport {
    var onMessage: (([String: Any]) -> Void)?
    var onFailure: ((String) -> Void)?
    var onStatus: ((String) -> Void)?
    private let queue = DispatchQueue(label: "mactab.inputshare.transport", qos: .userInteractive)
    private var connection: NWConnection?
    private var helperProcess: Process?
    private var helperOutput: Pipe?
    private var device: TabletDevice?
    private var port: Int?
    private var remotePath: String?
    private var generation = 0
    private var buffer = Data()
    private var timer: DispatchSourceTimer?
    private var heartbeatGeneration = 0
    private var pendingSends = 0
    private var pingID: UInt64 = 0
    private var fastPing = false

    static var adb: URL {
        if let p = ProcessInfo.processInfo.environment["ADB"] { return URL(fileURLWithPath: p) }
        return FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Android/sdk/platform-tools/adb")
    }
    static var helper: URL? {
        if let p = ProcessInfo.processInfo.environment["INPUT_SHARE_HELPER"] { return URL(fileURLWithPath: p) }
        return Bundle.main.url(forResource: "input-share-helper", withExtension: "jar")
    }
    static func devices(completion: @escaping (Result<[TabletDevice], Error>) -> Void) {
        DispatchQueue.global(qos: .userInitiated).async {
            let result = Result { () -> [TabletDevice] in
                let output = try command(["devices", "-l"])
                return output.split(separator: "\n").compactMap { line in
                    // ADB uses spaces or tabs; an mDNS serial itself may contain spaces.
                    let text = String(line)
                    guard let delimiter = text.range(of: #"\s+device(?:\s|$)"#, options: .regularExpression) else { return nil }
                    let serial = String(text[..<delimiter.lowerBound])
                    let details = text[delimiter.upperBound...]
                    let model = details.split(separator: " ").first(where: { $0.hasPrefix("model:") })?.dropFirst(6)
                    return TabletDevice(serial: serial, model: String(model ?? "Android"))
                }
            }
            DispatchQueue.main.async { completion(result) }
        }
    }

    /// ADB's mDNS suffix or IP:port may change; never choose a different tablet by model alone.
    static func resolve(target:TabletDevice, deviceID:String?, completion:@escaping (Result<TabletDevice?,Error>) -> Void) {
        devices { result in
            switch result {
            case .failure(let e): completion(.failure(e))
            case .success(let devices):
                if let exact = devices.first(where:{ $0.serial == target.serial }) { completion(.success(exact)); return }
                guard let deviceID, !deviceID.isEmpty else { completion(.success(nil)); return }
                DispatchQueue.global(qos:.userInitiated).async {
                    let matched = devices.first { candidate in
                        guard candidate.model == target.model else { return false }
                        let serial = try? command(["-s",candidate.serial,"shell","getprop","ro.serialno"],timeout:3)
                        return serial?.trimmingCharacters(in:.whitespacesAndNewlines) == deviceID
                    }
                    DispatchQueue.main.async { completion(.success(matched)) }
                }
            }
        }
    }

    func start(device target: TabletDevice) {
        queue.async {
            self.cleanup(); self.generation += 1
            let g = self.generation
            do {
                guard let jar = Self.helper, FileManager.default.fileExists(atPath: jar.path) else {
                    throw ShareError.message("입력 보조 파일이 없습니다. scripts/build.py로 만든 앱을 실행하세요.")
                }
                let model = try Self.command(["-s", target.serial, "shell", "getprop", "ro.product.model"]).trimmingCharacters(in: .whitespacesAndNewlines)
                guard model.hasPrefix("SM-X") else { throw ShareError.message("Galaxy Tab 대상인지 확인하세요: \(model)") }
                self.device = target
                let name = "mactab-inputshare-" + UUID().uuidString.lowercased()
                var random = [UInt8](repeating: 0, count: 32)
                guard SecRandomCopyBytes(kSecRandomDefault, random.count, &random) == errSecSuccess else { throw ShareError.message("세션 키 생성 실패") }
                let token = random.map { String(format: "%02x", $0) }.joined()
                let remote = "/data/local/tmp/\(name).jar"; self.remotePath = remote
                self.status("갤탭 입력 장치 준비 중")
                _ = try Self.command(["-s", target.serial, "push", jar.path, remote])
                let p = Process(); p.executableURL = Self.adb
                p.arguments = ["-s", target.serial, "shell", "CLASSPATH=\(remote)", "app_process", "/", "com.mactab.inputshare.Main", name, token]
                let pipe = Pipe(); p.standardOutput = pipe; p.standardError = pipe
                self.helperProcess = p; self.helperOutput = pipe
                let ready = ReadySignal()
                pipe.fileHandleForReading.readabilityHandler = { handle in ready.feed(handle.availableData) }
                p.terminationHandler = { _ in ready.finish() }
                try p.run()
                guard ready.wait() else { throw ShareError.message("갤탭 입력 서비스 시작 실패: \(ready.message)") }
                let output = try Self.command(["-s", target.serial, "forward", "tcp:0", "localabstract:\(name)"])
                guard let port = Int(output.trimmingCharacters(in: .whitespacesAndNewlines)), let endpoint = NWEndpoint.Port(rawValue: UInt16(port)) else {
                    throw ShareError.message("ADB 입력 연결 포트를 만들지 못했습니다.")
                }
                self.port = port
                let tcp = NWProtocolTCP.Options(); tcp.noDelay = true
                let connection = NWConnection(host: "127.0.0.1", port: endpoint, using: NWParameters(tls: nil, tcp: tcp))
                self.connection = connection
                connection.stateUpdateHandler = { [weak self] state in
                    guard let self, self.generation == g else { return }
                    switch state {
                    case .ready:
                        self.sendNow(["type": "hello", "protocol": 1, "token": token], generation: g)
                        self.receive(connection, generation: g)
                        self.startHeartbeat(generation: g)
                    case .failed(let e): self.fail("입력 연결 오류: \(e.localizedDescription)", generation: g)
                    case .waiting(let e): self.fail("입력 연결 대기: \(e.localizedDescription)", generation: g)
                    default: break
                    }
                }
                connection.start(queue: self.queue)
            } catch { self.fail(error.localizedDescription, generation: g) }
        }
    }

    func send(_ message: [String: Any]) {
        queue.async { self.sendNow(message, generation: self.generation) }
    }
    func setInteractive(_ on: Bool) {
        queue.async {
            guard self.fastPing != on else { return }
            self.fastPing = on
            if self.timer != nil { self.scheduleHeartbeat(generation: self.heartbeatGeneration) }
        }
    }
    func stop() { queue.async { self.generation += 1; self.cleanup() } }

    private func sendNow(_ message: [String: Any], generation g: Int) {
        guard let c = connection, generation == g else { return }
        guard pendingSends < 128 else { fail("입력 전송이 밀려 Mac 제어로 복귀했습니다.", generation: g); return }
        do {
            var data = try JSONSerialization.data(withJSONObject: message); data.append(10)
            guard data.count <= 4096 else { throw ShareError.message("입력 메시지 크기 초과") }
            pendingSends += 1
            c.send(content: data, completion: .contentProcessed { [weak self] error in
                guard let self, self.generation == g else { return }
                self.pendingSends -= 1
                if let error { self.fail(error.localizedDescription, generation: g) }
            })
        } catch { fail(error.localizedDescription, generation: g) }
    }

    private func receive(_ c: NWConnection, generation g: Int) {
        c.receive(minimumIncompleteLength: 1, maximumLength: 32768) { [weak self] data, _, done, error in
            guard let self, self.generation == g else { return }
            if let data {
                self.buffer.append(data)
                while let end = self.buffer.firstIndex(of: 10) {
                    let line = self.buffer.prefix(upTo: end); self.buffer.removeSubrange(...end)
                    guard line.count <= 8192, let object = try? JSONSerialization.jsonObject(with: line) as? [String: Any] else {
                        self.fail("갤탭에서 잘못된 입력 상태를 받았습니다.", generation: g); return
                    }
                    DispatchQueue.main.async { self.onMessage?(object) }
                }
                if self.buffer.count > 8192 { self.fail("입력 상태 메시지 크기 초과", generation: g); return }
            }
            if let error { self.fail(error.localizedDescription, generation: g) }
            else if done { self.fail("갤탭 입력 연결이 종료됐습니다.", generation: g) }
            else { self.receive(c, generation: g) }
        }
    }

    private func startHeartbeat(generation g: Int) {
        heartbeatGeneration = g
        scheduleHeartbeat(generation: g)
    }

    private func scheduleHeartbeat(generation g: Int) {
        guard self.generation == g else { return }
        timer?.cancel()
        let intervalMs = fastPing ? 100 : 1500
        let leewayMs = fastPing ? 15 : 300
        let t = DispatchSource.makeTimerSource(queue: queue); timer = t
        t.schedule(deadline: .now() + .milliseconds(intervalMs), repeating: .milliseconds(intervalMs), leeway: .milliseconds(leewayMs))
        t.setEventHandler { [weak self] in
            guard let self, self.generation == g else { return }
            self.pingID &+= 1
            self.sendNow(["type": "ping", "id": self.pingID], generation: g)
        }
        t.resume()
    }

    private func fail(_ message: String, generation g: Int) {
        guard generation == g else { return }
        generation += 1; cleanup()
        DispatchQueue.main.async { self.onFailure?(message) }
    }
    private func status(_ text: String) { DispatchQueue.main.async { self.onStatus?(text) } }
    private func cleanup() {
        timer?.cancel(); timer = nil
        connection?.cancel(); connection = nil
        helperOutput?.fileHandleForReading.readabilityHandler = nil
        if let p = helperProcess, p.isRunning { p.terminate() }
        helperProcess = nil; helperOutput = nil
        if let device {
            if let port { _ = try? Self.command(["-s", device.serial, "forward", "--remove", "tcp:\(port)"], timeout: 2) }
            if let remotePath { _ = try? Self.command(["-s", device.serial, "shell", "rm", remotePath], timeout: 2) }
        }
        port = nil; remotePath = nil; device = nil; buffer.removeAll(); pendingSends = 0; fastPing = false
    }

    private static func command(_ args: [String], timeout: TimeInterval = 10) throws -> String {
        guard FileManager.default.isExecutableFile(atPath: adb.path) else { throw ShareError.message("ADB 경로를 찾지 못했습니다: \(adb.path)") }
        let p = Process(); p.executableURL = adb; p.arguments = args
        let output = Pipe(); p.standardOutput = output; p.standardError = output
        let deadline = DispatchWorkItem { if p.isRunning { p.terminate() } }
        try p.run(); DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: deadline)
        let data = output.fileHandleForReading.readDataToEndOfFile(); p.waitUntilExit(); deadline.cancel()
        let text = String(decoding: data, as: UTF8.self)
        guard p.terminationStatus == 0 else { throw ShareError.message("ADB: \(text.trimmingCharacters(in: .whitespacesAndNewlines))") }
        return text
    }
}

private final class ReadySignal {
    private let semaphore = DispatchSemaphore(value: 0)
    private let lock = NSLock()
    private var text = "", isReady = false
    var message: String { lock.lock(); defer { lock.unlock() }; return String(text.suffix(600)) }
    func feed(_ data: Data) {
        lock.lock(); text += String(decoding: data, as: UTF8.self)
        if text.split(separator: "\n").contains("READY") { isReady = true; semaphore.signal() }
        if text.count > 4096 { text = String(text.suffix(4096)) }
        lock.unlock()
    }
    func finish() { semaphore.signal() }
    func wait() -> Bool { _ = semaphore.wait(timeout: .now() + 12); lock.lock(); defer { lock.unlock() }; return isReady }
}
