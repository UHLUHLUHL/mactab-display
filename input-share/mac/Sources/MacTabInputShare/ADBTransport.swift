import Darwin
import Foundation
import Network
import Security

struct TabletDevice: Equatable {
    let serial: String
    let model: String
    var label: String { "\(model) · \(serial) (ADB 폴백)" }
}

struct ADBPairingService: Equatable {
    let instance: String
    let endpoint: String
}

enum ShareError: LocalizedError {
    case message(String)
    var errorDescription: String? { if case .message(let s) = self { return s }; return nil }
}

/// Owns only its helper process and ADB forwarding rule. Never restarts the shared ADB server: it talks to
/// a private ADB server on [serverPort] instead, so a shared server that lost the network (seen: one left
/// running across a network change answered "No route to host" and saw no mDNS services while a fresh one
/// connected at once) or another tool's state cannot block Input Share. Pairing keys (~/.android) are shared.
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
    /// The private ADB server's port (ADB_SERVER_PORT overrides; the shared server is on 5037).
    static var serverPort: String { ProcessInfo.processInfo.environment["MACTAB_ADB_SERVER_PORT"] ?? "5047" }
    /// Stops the private ADB server (on quit); the shared server is left alone.
    static func stopServer() { _ = try? command(["kill-server"], timeout: 3) }
    private static var wirelessError: String?
    private(set) static var lastAuthRejected = false
    static var helper: URL? {
        if let p = ProcessInfo.processInfo.environment["INPUT_SHARE_HELPER"] { return URL(fileURLWithPath: p) }
        return Bundle.main.url(forResource: "input-share-helper", withExtension: "jar")
    }
    static func devices(completion: @escaping (Result<[TabletDevice], Error>) -> Void) {
        DispatchQueue.global(qos: .userInitiated).async {
            let result = Result { () -> [TabletDevice] in
                freshServerOnce()
                var list = try parseDevices(command(["devices", "-l"]))
                // ADB's own mDNS discovery can stop seeing a paired tablet after the Mac changes networks
                // (home Wi‑Fi ↔ hotspot), so its auto-connect never happens although Bonjour still lists
                // the tablet's wireless debugging service. Connect to it directly then.
                if !list.contains(where: { $0.model.hasPrefix("SM_X") }) {
                    if reconnectWireless(known: list) { list = try parseDevices(command(["devices", "-l"])) }
                    // Bonjour lists the tablet but the Mac cannot reach it: say why instead of "check wireless debugging".
                    if list.isEmpty, let why = wirelessError { throw ShareError.message(why) }
                }
                return list
            }
            DispatchQueue.main.async { completion(result) }
        }
    }

    private static var serverChecked = false
    /// A private server left from an earlier run (the app quit without cleanup, or its bundle was replaced) may
    /// have lost the network; start each run with one this app started.
    private static func freshServerOnce() {
        wirelessLock.lock(); defer { wirelessLock.unlock() }
        guard !serverChecked, serverPort != "5037" else { return }
        serverChecked = true
        _ = try? command(["kill-server"], timeout: 5)
    }

    private static let wirelessLock = NSLock()
    private static var lastWirelessTry = Date.distantPast
    /// Finds paired wireless-debugging services with Bonjour and `adb connect`s them; keeps only Galaxy Tabs.
    /// At most every 15 s. Returns whether a tablet was connected.
    private static func reconnectWireless(known: [TabletDevice]) -> Bool {
        wirelessLock.lock(); defer { wirelessLock.unlock() }
        guard Date().timeIntervalSince(lastWirelessTry) > 15 else { return false }
        lastWirelessTry = Date()
        if connectWireless(known: known) { return true }
        // A server can lose the network for good while ping and a fresh server reach the tablet (seen twice: the
        // shared one, and ours after the app bundle that started it was replaced; cause not pinned down). Ours is
        // private, so restart it once and try again.
        guard noRoute, serverPort != "5037" else { return false }
        log("wireless: no route from this server, restarting it")
        _ = try? command(["kill-server"], timeout: 5)
        return connectWireless(known: [])
    }

    private static var noRoute = false
    private static func connectWireless(known: [TabletDevice]) -> Bool {
        let dnsSD = URL(fileURLWithPath: "/usr/bin/dns-sd")
        let browse = run(dnsSD, ["-B", "_adb-tls-connect._tcp", "."], timeout: 2.5)
        log("wireless: browse \(browse.count) bytes")
        let instances = Set(matches(#"\bAdd\s+\d+\s+\d+\s+local\.\s+_adb-tls-connect\._tcp\.\s+(\S+)"#, in: browse))
        var connected = false
        wirelessError = nil; noRoute = false; lastAuthRejected = false
        let serverPID = privateServerPID()
        for instance in instances.sorted() where !known.contains(where: { $0.serial.hasPrefix(instance) }) {
            let details = run(dnsSD, ["-L", instance, "_adb-tls-connect._tcp", "local."], timeout: 2.5, until: #"can be reached at"#)
            guard let reach = matches(#"can be reached at ([^\s:]+):(\d+)"#, in: details, groups: 2).first else { continue }
            let resolved = run(dnsSD, ["-G", "v4", reach[0]], timeout: 2.5, until: #"(?:\d{1,3}\.){3}\d{1,3}"#)
            let ip = matches(#"\b((?:\d{1,3}\.){3}\d{1,3})\b"#, in: resolved).first ?? reach[0]
            let portNum = UInt16(reach[1]) ?? 0
            let endpoint = "\(ip):\(reach[1])"
            log("wireless: \(instance) → \(endpoint)")
            let attemptAt = Date()
            let out = (try? command(["connect", endpoint], timeout: 8)) ?? ""
            log("wireless: connect \(out.trimmingCharacters(in: .whitespacesAndNewlines))")
            guard out.contains("connected to") else {
                if out.contains("No route to host") {
                    noRoute = true
                    wirelessError = "갤탭(\(ip))에 접근하지 못했습니다 · 시스템 설정 > 개인정보 보호 및 보안 > 로컬 네트워크에서 MacTab Input Share를 켜 주세요"
                } else if portNum > 0, canConnectTCP(host: ip, port: portNum, timeoutMs: 1200) {
                    // TCP reached the wireless debugging port, but `adb connect` failed.
                    // Both shared (5037) and private (5047) ADB servers write to the same adb.<uid>.log,
                    // so only classify as auth rejection when timestamp + server PID + target endpoint/instance match.
                    let pid = serverPID ?? privateServerPID()
                    if hasMatchingTLSAuthError(since: attemptAt.addingTimeInterval(-2.0), serverPID: pid, endpoint: endpoint, instance: instance) {
                        lastAuthRejected = true
                        wirelessError = "갤탭(\(ip)) 무선 디버깅 인증이 거부됐습니다 (SSLV3_ALERT_CERTIFICATE_UNKNOWN) · ‘무선 ADB 페어링’으로 다시 연결하세요"
                    } else {
                        wirelessError = "갤탭(\(ip)) 무선 디버깅 포트에 닿았지만 ADB 연결에 실패했습니다 · ‘무선 ADB 페어링’을 시도하거나 무선 디버깅을 확인하세요"
                    }
                }
                continue
            }
            let model = (try? command(["-s", endpoint, "shell", "getprop", "ro.product.model"], timeout: 4))?
                .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            if model.hasPrefix("SM-X") { connected = true } else { _ = try? command(["disconnect", endpoint], timeout: 4) }
        }
        return connected
    }

    static func discoverPairingServices(completion: @escaping ([ADBPairingService]) -> Void) {
        DispatchQueue.global(qos: .userInitiated).async {
            let dnsSD = URL(fileURLWithPath: "/usr/bin/dns-sd")
            let browse = run(dnsSD, ["-B", "_adb-tls-pairing._tcp", "."], timeout: 2.5)
            let instances = Set(matches(#"\bAdd\s+\d+\s+\d+\s+local\.\s+_adb-tls-pairing\._tcp\.\s+(\S+)"#, in: browse))
            var found: [ADBPairingService] = []
            for instance in instances.sorted() {
                let details = run(dnsSD, ["-L", instance, "_adb-tls-pairing._tcp", "local."], timeout: 2.5, until: #"can be reached at"#)
                guard let reach = matches(#"can be reached at ([^\s:]+):(\d+)"#, in: details, groups: 2).first else { continue }
                let resolved = run(dnsSD, ["-G", "v4", reach[0]], timeout: 2.5, until: #"(?:\d{1,3}\.){3}\d{1,3}"#)
                let ip = matches(#"\b((?:\d{1,3}\.){3}\d{1,3})\b"#, in: resolved).first ?? reach[0]
                found.append(ADBPairingService(instance: instance, endpoint: "\(ip):\(reach[1])"))
            }
            DispatchQueue.main.async { completion(found) }
        }
    }

    static func pairWireless(endpoint: String, code: String, completion: @escaping (Result<String, Error>) -> Void) {
        let ep = endpoint.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanCode = code.filter(\.isNumber)
        DispatchQueue.global(qos: .userInitiated).async {
            let result = Result { () -> String in
                guard !ep.isEmpty, cleanCode.count == 6 else {
                    throw ShareError.message("IP:포트와 6자리 페어링 코드를 입력하세요.")
                }
                let out = try command(["pair", ep, cleanCode], timeout: 15)
                let trimmed = out.trimmingCharacters(in: .whitespacesAndNewlines)
                guard trimmed.lowercased().contains("successfully paired") else {
                    throw ShareError.message(trimmed.isEmpty ? "무선 ADB 페어링에 실패했습니다." : trimmed)
                }
                wirelessLock.lock()
                lastWirelessTry = .distantPast
                lastAuthRejected = false
                wirelessError = nil
                wirelessLock.unlock()
                return trimmed
            }
            DispatchQueue.main.async { completion(result) }
        }
    }

    private static func privateServerPID() -> Int? {
        let lsof = URL(fileURLWithPath: "/usr/sbin/lsof")
        guard FileManager.default.isExecutableFile(atPath: lsof.path) else { return nil }
        let out = run(lsof, ["-nP", "-iTCP:\(serverPort)", "-sTCP:LISTEN", "-t"], timeout: 1.5)
        return out.split(whereSeparator: \.isNewline).compactMap { Int($0.trimmingCharacters(in: .whitespaces)) }.first
    }

    private static func canConnectTCP(host: String, port: UInt16, timeoutMs: Int32) -> Bool {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { return false }
        defer { close(fd) }
        let old = fcntl(fd, F_GETFL, 0)
        _ = fcntl(fd, F_SETFL, old | O_NONBLOCK)
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = port.bigEndian
        guard inet_pton(AF_INET, host, &addr.sin_addr) == 1 else { return false }
        let rc = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        if rc != 0 && errno != EINPROGRESS { return false }
        var pfd = pollfd(fd: fd, events: Int16(POLLOUT), revents: 0)
        guard poll(&pfd, 1, timeoutMs) > 0, (pfd.revents & Int16(POLLOUT)) != 0 else { return false }
        var errVal: Int32 = 0
        var errLen = socklen_t(MemoryLayout<Int32>.size)
        getsockopt(fd, SOL_SOCKET, SO_ERROR, &errVal, &errLen)
        return errVal == 0
    }

    /// Reads only the tail of `$TMPDIR/adb.<uid>.log` and verifies timestamp, server PID, and target match.
    private static func hasMatchingTLSAuthError(since: Date, serverPID: Int?, endpoint: String, instance: String) -> Bool {
        let logURL = URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent("adb.\(getuid()).log")
        guard let fh = try? FileHandle(forReadingFrom: logURL) else { return false }
        defer { try? fh.close() }
        let fileSize = fh.seekToEndOfFile()
        let readLen: UInt64 = min(fileSize, 65536)
        fh.seek(toFileOffset: fileSize - readLen)
        let tail = String(decoding: fh.readDataToEndOfFile(), as: UTF8.self)
        let lines = tail.split(separator: "\n").map(String.init)
        let cal = Calendar.current
        let year = cal.component(.year, from: since)
        let df = DateFormatter()
        df.locale = Locale(identifier: "en_US_POSIX")
        df.dateFormat = "yyyy-MM-dd HH:mm:ss.SSS"

        // ADB log format: `MM-DD HH:MM:SS.mmm <pid> <tid> <lvl> adb : ...`
        // A TLS error line is immediately followed (same PID/TID) by a transport line mentioning endpoint or instance.
        for i in lines.indices {
            let line = lines[i]
            let isAuthErr = line.contains("SSLV3_ALERT_CERTIFICATE_UNKNOWN") ||
                line.contains("CERTIFICATE_UNKNOWN") ||
                line.contains("failed to authenticate")
            guard isAuthErr else { continue }
            let parts = line.split(separator: " ", omittingEmptySubsequences: true)
            guard parts.count >= 4, let linePID = Int(parts[2]) else { continue }
            if let serverPID, linePID != serverPID { continue }
            let tsStr = "\(year)-\(parts[0]) \(parts[1])"
            if let ts = df.date(from: tsStr), ts < since { continue }
            let windowEnd = min(lines.count - 1, i + 3)
            for j in i...windowEnd {
                let candidate = lines[j]
                if candidate.contains(endpoint) || candidate.contains(instance) {
                    let cParts = candidate.split(separator: " ", omittingEmptySubsequences: true)
                    if cParts.count >= 3, Int(cParts[2]) == linePID {
                        return true
                    }
                }
            }
        }
        return false
    }

    private static func log(_ s: String) { if ProcessInfo.processInfo.environment["MACTAB_ADB_DEBUG"] != nil { FileHandle.standardError.write((s + "\n").data(using: .utf8)!) } }

    /// Runs [exe] until it exits, [timeout] passes, or its output matches [until]; returns the output.
    private static func run(_ exe: URL, _ args: [String], timeout: TimeInterval, until: String? = nil) -> String {
        let p = Process(); p.executableURL = exe; p.arguments = args
        let pipe = Pipe(); p.standardOutput = pipe; p.standardError = pipe
        let lock = NSLock(); var text = ""
        let done = DispatchSemaphore(value: 0)
        pipe.fileHandleForReading.readabilityHandler = { h in
            let d = h.availableData
            lock.lock(); text += String(decoding: d, as: UTF8.self); let t = text; lock.unlock()
            if d.isEmpty || (until.map { t.range(of: $0, options: .regularExpression) != nil } ?? false) { done.signal() }
        }
        p.terminationHandler = { _ in done.signal() }
        guard (try? p.run()) != nil else { return "" }
        _ = done.wait(timeout: .now() + timeout)
        if p.isRunning { p.terminate() }
        p.waitUntilExit()
        pipe.fileHandleForReading.readabilityHandler = nil
        lock.lock(); defer { lock.unlock() }; return text
    }

    private static func matches(_ pattern: String, in text: String) -> [String] {
        matches(pattern, in: text, groups: 1).map { $0[0] }
    }
    private static func matches(_ pattern: String, in text: String, groups: Int) -> [[String]] {
        guard let re = try? NSRegularExpression(pattern: pattern) else { return [] }
        let ns = text as NSString
        return re.matches(in: text, range: NSRange(location: 0, length: ns.length)).map { m in
            (1...groups).map { ns.substring(with: m.range(at: $0)) }
        }
    }

    private static func parseDevices(_ output: String) -> [TabletDevice] {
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
                let p = Process(); p.executableURL = Self.adb; p.environment = Self.adbEnvironment()
                p.arguments = ["-P", Self.serverPort, "-s", target.serial, "shell", "CLASSPATH=\(remote)", "app_process", "/", "com.mactab.inputshare.Main", name, token]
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

    private static func adbEnvironment() -> [String: String] {
        var env = ProcessInfo.processInfo.environment
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        env["HOME"] = home
        if env["ANDROID_USER_HOME"] == nil || env["ANDROID_USER_HOME"]?.isEmpty == true {
            env["ANDROID_USER_HOME"] = home + "/.android"
        }
        return env
    }

    private static func command(_ args: [String], timeout: TimeInterval = 10) throws -> String {
        guard FileManager.default.isExecutableFile(atPath: adb.path) else { throw ShareError.message("ADB 경로를 찾지 못했습니다: \(adb.path)") }
        let p = Process(); p.executableURL = adb; p.arguments = ["-P", serverPort] + args; p.environment = adbEnvironment()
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
