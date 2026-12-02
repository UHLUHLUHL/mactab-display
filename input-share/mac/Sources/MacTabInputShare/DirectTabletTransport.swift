import CryptoKit
import Foundation
import Network
import Security
import os

struct DirectTabletTarget: Equatable, Hashable {
    let id: String
    let model: String
    let host: String?
    let port: UInt16
    let bonjourName: String?
    /// SHA-256 fingerprint of the TLS server certificate to pin (hosted by Shizuku InputWorkerService).
    let fingerprint: String
    /// Persistent paired tablet identity fingerprint (AndroidKeyStore) used for recovery matching.
    let tabletFingerprint: String
    /// Short-lived (30s TTL) single-use token issued by the tablet over the authenticated MacTab
    /// control channel. Held strictly in memory and never persisted to disk or Keychain.
    let token: String
    let expiresAt: Date

    var label: String {
        if let host, !host.isEmpty {
            return "\(model) · 직접 TLS (Shizuku · \(host))"
        }
        return "\(model) · 직접 TLS (Shizuku)"
    }
}

/// Direct TLS 1.3 + SHA-256 fingerprint-pinned transport to MacTab Android's InputShareService
/// (Shizuku Binder worker). Consumes the 0600 handoff file (`input-share-direct.json`) written by
/// the MacTab Go server after receiving a short-lived single-use token over the authenticated
/// protocol-v2 control channel.
final class DirectTabletTransport {
    var onMessage: (([String: Any]) -> Void)?
    var onFailure: ((String) -> Void)?
    var onStatus: ((String) -> Void)?

    private let queue = DispatchQueue(label: "mactab.inputshare.directtablet", qos: .userInteractive)
    private var connection: NWConnection?
    private var generation = 0
    private let liveGeneration = OSAllocatedUnfairLock<Int>(initialState: 0)
    private var buffer = Data()
    private var timer: DispatchSourceTimer?
    private var heartbeatGeneration = 0
    private var receivedHello = false
    private var helloSent = false
    private var pendingSends = 0
    private var coalescedPointer: [String: Any]?
    private var pingID: UInt64 = 0
    private var lastInputSent = -Double.infinity
    private var lastConfirmedInput = -Double.infinity
    private var lastConfirmedSequence: UInt64 = 0
    private var fastPing = false
    private var activeEpoch: UInt64 = 0

    private static let bonjourType = "_mactab-tab-input._tcp"

    private struct HandoffPayload: Codable {
        let host: String
        let port: Int
        let fingerprint: String
        let tabletFingerprint: String?
        let token: String
        let model: String
        let updatedAt: Double
    }

    private static var browser: NWBrowser?
    private static var discoveredServices: [(name: String, type: String, domain: String, fpPrefix: String?, model: String?)] = []
    private static var listeners: [UUID: ([DirectTabletTarget]) -> Void] = [:]

    private static var handoffURL: URL {
        let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Application Support", isDirectory: true)
        return support.appendingPathComponent("MacTab", isDirectory: true).appendingPathComponent("input-share-direct.json")
    }

    @discardableResult
    static func startDiscovery(onChange: @escaping ([DirectTabletTarget]) -> Void) -> UUID {
        let id = UUID()
        listeners[id] = onChange
        startBonjourIfNeeded()
        onChange([])
        return id
    }

    static func refreshDiscovery() {
        startBonjourIfNeeded()
        notifyListeners()
    }

    /// Consumes and deletes the 0600 handoff file written by MacTab Go server after receiving a
    /// short-lived single-use token over the authenticated protocol-v2 control channel.
    static func consumeHandoff(recovery: Bool = false) -> DirectTabletTarget? {
        let url = recovery ? handoffURL.appendingPathExtension("recovery") : handoffURL
        let claimed = url.appendingPathExtension("reading")
        guard rename(url.path, claimed.path) == 0 else { return nil }
        defer { try? FileManager.default.removeItem(at: claimed) }
        guard let data = try? Data(contentsOf: claimed),
              let payload = try? JSONDecoder().decode(HandoffPayload.self, from: data) else {
            return nil
        }
        let age = Date().timeIntervalSince1970 - payload.updatedAt
        guard age >= -5 && age < 30,
              !payload.host.isEmpty,
              payload.port > 0, payload.port <= 65535,
              payload.fingerprint.count == 64,
              payload.token.count == 64 else {
            return nil
        }
        let fp = payload.fingerprint.lowercased()
        let tabFP = (payload.tabletFingerprint?.count == 64 ? payload.tabletFingerprint! : fp).lowercased()
        let model = payload.model.isEmpty ? "Galaxy Tab" : payload.model
        let port = UInt16(payload.port)
        return DirectTabletTarget(
            id: "direct:\(tabFP)",
            model: model,
            host: payload.host,
            port: port,
            bonjourName: nil,
            fingerprint: fp,
            tabletFingerprint: tabFP,
            token: payload.token,
            expiresAt: Date(timeIntervalSince1970: payload.updatedAt + 29)
        )
    }

    /// Bonjour discovery is used only to inspect live direct-TLS tablet advertisements (never carries tokens).
    static func hasAdvertisedTablet() -> Bool {
        !discoveredServices.isEmpty
    }

    private static func startBonjourIfNeeded() {
        if browser != nil { return }
        let params = NWParameters.tcp
        params.includePeerToPeer = true
        let b = NWBrowser(for: .bonjourWithTXTRecord(type: bonjourType, domain: nil), using: params)
        b.browseResultsChangedHandler = { results, _ in
            var parsed: [(name: String, type: String, domain: String, fpPrefix: String?, model: String?)] = []
            for result in results {
                guard case .service(let name, let type, let domain, _) = result.endpoint else { continue }
                var fpPrefix: String?
                var model: String?
                if case .bonjour(let txt) = result.metadata {
                    fpPrefix = txt["fp"]
                    model = txt["model"]
                }
                parsed.append((name, type, domain, fpPrefix, model))
            }
            DispatchQueue.main.async {
                discoveredServices = parsed
                notifyListeners()
            }
        }
        b.stateUpdateHandler = { state in
            if case .failed = state {
                b.cancel()
                DispatchQueue.main.async { browser = nil }
            }
        }
        browser = b
        b.start(queue: DispatchQueue.global(qos: .utility))
    }

    private static func notifyListeners() {
        for cb in listeners.values {
            cb([])
        }
    }

    func start(target: DirectTabletTarget) {
        queue.async { [weak self] in
            guard let self else { return }
            self.cleanup()
            self.generation += 1
            let g = self.generation
            self.liveGeneration.withLock { $0 = g }
            self.status("\(target.model)에 직접 TLS (Shizuku) 연결 중", generation: g)

            let endpoint: NWEndpoint
            if let host = target.host, !host.isEmpty, let port = NWEndpoint.Port(rawValue: target.port) {
                endpoint = .hostPort(host: NWEndpoint.Host(host), port: port)
            } else if let bonjourName = target.bonjourName, !bonjourName.isEmpty {
                endpoint = .service(name: bonjourName, type: Self.bonjourType, domain: "local.", interface: nil)
            } else {
                self.fail("갤탭 직접 TLS 주소를 찾지 못했습니다", generation: g)
                return
            }

            let tcp = NWProtocolTCP.Options()
            tcp.noDelay = true
            tcp.enableKeepalive = true
            let tls = NWProtocolTLS.Options()
            sec_protocol_options_set_min_tls_protocol_version(tls.securityProtocolOptions, .TLSv13)
            let expectedFP = target.fingerprint.lowercased()
            sec_protocol_options_set_verify_block(tls.securityProtocolOptions, { [weak self] _, trust, complete in
                guard let self, self.generation == g else { complete(false); return }
                let native = sec_trust_copy_ref(trust).takeRetainedValue()
                guard let cert = (SecTrustCopyCertificateChain(native) as? [SecCertificate])?.first else {
                    complete(false)
                    return
                }
                let der = SecCertificateCopyData(cert) as Data
                let fp = SHA256.hash(data: der).map { String(format: "%02x", $0) }.joined()
                complete(fp == expectedFP)
            }, self.queue)

            let params = NWParameters(tls: tls, tcp: tcp)
            let conn = NWConnection(to: endpoint, using: params)
            self.connection = conn

            conn.stateUpdateHandler = { [weak self] state in
                guard let self, self.generation == g else { return }
                switch state {
                case .ready:
                    self.sendNow(["type": "hello", "protocol": 1, "token": target.token], generation: g)
                    self.helloSent = true
                    self.receive(conn, generation: g)
                    self.startHeartbeat(generation: g)
                case .failed(let err):
                    self.fail("갤탭 직접 TLS 연결 오류: \(err.localizedDescription)", generation: g)
                case .waiting:
                    break // Network.framework can recover before the handshake deadline.
                default:
                    break
                }
            }
            conn.start(queue: self.queue)

            self.queue.asyncAfter(deadline: .now() + 5.0) { [weak self, weak conn] in
                guard let self, let conn, self.generation == g else { return }
                if !self.receivedHello && conn.state != .cancelled {
                    self.fail("갤탭 직접 TLS 인증 응답 시간 초과", generation: g)
                }
            }
        }
    }

    func send(_ message: [String: Any]) {
        queue.async {
            guard self.helloSent else { return }
            self.enqueueOrSend(message, generation: self.generation)
        }
    }

    func setActiveEpoch(_ epoch: UInt64) {
        queue.async { self.activeEpoch = epoch }
    }

    func setInteractive(_ on: Bool, epoch: UInt64 = 0) {
        queue.async {
            self.lastInputSent = -.infinity
            self.lastConfirmedSequence = 0
            self.lastConfirmedInput = -.infinity
            self.activeEpoch = on ? epoch : 0
            guard self.fastPing != on else { return }
            self.fastPing = on
            if self.timer != nil { self.scheduleHeartbeat(generation: self.heartbeatGeneration) }
        }
    }

    func stop() {
        queue.async {
            self.generation += 1
            self.liveGeneration.withLock { $0 = self.generation }
            self.cleanup()
        }
    }

    private func enqueueOrSend(_ message: [String: Any], generation g: Int) {
        guard connection != nil, generation == g else { return }
        if (message["type"] as? String) == "pointer", message["ack"] == nil, pendingSends > 0 {
            let epoch = (message["epoch"] as? NSNumber)?.uint64Value ?? 0
            let buttons = (message["buttons"] as? NSNumber)?.intValue ?? 0
            if var prev = coalescedPointer {
                let prevEpoch = (prev["epoch"] as? NSNumber)?.uint64Value ?? 0
                let prevButtons = (prev["buttons"] as? NSNumber)?.intValue ?? 0
                if prevEpoch == epoch && prevButtons == buttons {
                    let dx = ((prev["dx"] as? NSNumber)?.intValue ?? 0) + ((message["dx"] as? NSNumber)?.intValue ?? 0)
                    let dy = ((prev["dy"] as? NSNumber)?.intValue ?? 0) + ((message["dy"] as? NSNumber)?.intValue ?? 0)
                    prev["dx"] = max(-32767, min(32767, dx))
                    prev["dy"] = max(-32767, min(32767, dy))
                    if let seq = message["seq"] { prev["seq"] = seq }
                    coalescedPointer = prev
                    return
                }
                coalescedPointer = nil
                sendNow(prev, generation: g)
            }
            coalescedPointer = message
            return
        }
        if let pending = coalescedPointer {
            coalescedPointer = nil
            sendNow(pending, generation: g)
        }
        sendNow(message, generation: g)
    }

    private func sendNow(_ message: [String: Any], generation g: Int) {
        guard let c = connection, generation == g else { return }
        guard pendingSends < 128 else {
            fail("입력 전송이 밀려 Mac 제어로 복귀했습니다.", generation: g)
            return
        }
        do {
            var data = try JSONSerialization.data(withJSONObject: message)
            data.append(10)
            guard data.count <= 4096 else { throw ShareError.message("입력 메시지 크기 초과") }
            if fastPing, message["seq"] != nil { lastInputSent = ProcessInfo.processInfo.systemUptime }
            pendingSends += 1
            c.send(content: data, completion: .contentProcessed { [weak self] error in
                guard let self, self.generation == g else { return }
                self.pendingSends -= 1
                if let error {
                    self.fail(error.localizedDescription, generation: g)
                    return
                }
                if self.pendingSends == 0, let pending = self.coalescedPointer {
                    self.coalescedPointer = nil
                    self.sendNow(pending, generation: g)
                }
            })
        } catch {
            fail(error.localizedDescription, generation: g)
        }
    }

    private func receive(_ c: NWConnection, generation g: Int) {
        c.receive(minimumIncompleteLength: 1, maximumLength: 32768) { [weak self] data, _, done, error in
            guard let self, self.generation == g else { return }
            if let data {
                self.buffer.append(data)
                while let end = self.buffer.firstIndex(of: 10) {
                    let line = self.buffer.prefix(upTo: end)
                    self.buffer.removeSubrange(...end)
                    guard line.count <= 8192,
                          let object = try? JSONSerialization.jsonObject(with: line) as? [String: Any] else {
                        self.fail("갤탭에서 잘못된 입력 상태를 받았습니다.", generation: g)
                        return
                    }
                    if object["type"] as? String == "hello" { self.receivedHello = true }
                    if self.fastPing, object["type"] as? String == "state",
                       (object["epoch"] as? NSNumber)?.uint64Value == self.activeEpoch,
                       let sequence = (object["lastSeq"] as? NSNumber)?.uint64Value,
                       sequence > self.lastConfirmedSequence {
                        self.lastConfirmedSequence = sequence
                        self.lastConfirmedInput = ProcessInfo.processInfo.systemUptime
                    }
                    DispatchQueue.main.async {
                        guard self.liveGeneration.withLock({ $0 == g }) else { return }
                        self.onMessage?(object)
                    }
                }
                if self.buffer.count > 8192 {
                    self.fail("입력 상태 메시지 크기 초과", generation: g)
                    return
                }
            }
            if let error { self.fail(error.localizedDescription, generation: g) }
            else if done { self.fail("갤탭 직접 TLS 연결이 종료됐습니다.", generation: g) }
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
        let t = DispatchSource.makeTimerSource(queue: queue)
        timer = t
        t.schedule(deadline: .now() + .milliseconds(intervalMs), repeating: .milliseconds(intervalMs), leeway: .milliseconds(leewayMs))
        t.setEventHandler { [weak self] in
            guard let self, self.generation == g else { return }
            let now = ProcessInfo.processInfo.systemUptime
            if self.fastPing && now - min(self.lastInputSent, self.lastConfirmedInput) < 0.075 { return }
            self.pingID &+= 1
            var payload: [String: Any] = ["type": "ping", "id": self.pingID]
            if self.activeEpoch > 0 { payload["epoch"] = self.activeEpoch }
            self.sendNow(payload, generation: g)
        }
        t.resume()
    }

    private func fail(_ message: String, generation g: Int) {
        guard generation == g else { return }
        generation += 1
        let nextG = generation
        liveGeneration.withLock { $0 = nextG }
        cleanup()
        DispatchQueue.main.async {
            guard self.liveGeneration.withLock({ $0 == nextG }) else { return }
            self.onFailure?(message)
        }
    }

    private func status(_ text: String, generation g: Int) {
        DispatchQueue.main.async {
            guard self.liveGeneration.withLock({ $0 == g }) else { return }
            self.onStatus?(text)
        }
    }

    private func cleanup() {
        timer?.cancel(); timer = nil
        connection?.stateUpdateHandler = nil
        connection?.cancel(); connection = nil
        buffer.removeAll(keepingCapacity: false)
        receivedHello = false
        helloSent = false
        pendingSends = 0
        coalescedPointer = nil
        fastPing = false
        activeEpoch = 0
        lastInputSent = -.infinity
        lastConfirmedSequence = 0
        lastConfirmedInput = -.infinity
    }
}
