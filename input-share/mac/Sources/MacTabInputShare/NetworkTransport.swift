import Darwin
import Foundation
import Network
import Security
import CryptoKit

struct NetworkPeer: Equatable, Hashable, Codable {
    enum EndpointKind: Equatable, Hashable, Codable {
        case bonjour(name: String, type: String, domain: String)
        case hostPort(host: String, port: UInt16)
    }

    let id: String
    let name: String
    let endpoint: EndpointKind
    var label: String {
        switch endpoint {
        case .bonjour:
            return "\(name) · Wi-Fi/LAN"
        case .hostPort(let host, let port):
            return "\(name) · \(host):\(port)"
        }
    }

    func isDiscoveryAlias(of other: NetworkPeer) -> Bool {
        if id == other.id || endpoint == other.endpoint { return true }
        // Bonjour's instance name and the UDP beacon carry the same agent
        // name. Two direct addresses are not merged merely by display name.
        let serviceName: String
        let directName: String
        switch (endpoint, other.endpoint) {
        case (.bonjour(let name, let type, _), .hostPort):
            guard type.trimmingCharacters(in:CharacterSet(charactersIn:".")) == "_mactab-input._tcp" else { return false }
            serviceName = name; directName = other.name
        case (.hostPort, .bonjour(let name, let type, _)):
            guard type.trimmingCharacters(in:CharacterSet(charactersIn:".")) == "_mactab-input._tcp" else { return false }
            serviceName = name; directName = self.name
        default: return false
        }
        return !serviceName.isEmpty && serviceName == directName
    }

    static func desktopPeers(_ candidates: [NetworkPeer]) -> [NetworkPeer] {
        var direct: [NetworkPeer] = [], services: [NetworkPeer] = []
        for peer in candidates {
            switch peer.endpoint {
            case .hostPort:
                if !direct.contains(where: { $0.id == peer.id || $0.endpoint == peer.endpoint }) { direct.append(peer) }
            case .bonjour:
                if !services.contains(where: { $0.id == peer.id || $0.endpoint == peer.endpoint }) { services.append(peer) }
            }
        }
        return direct + services.filter { service in
            // Keep ambiguous advertisements instead of hiding a different PC.
            direct.filter { service.isDiscoveryAlias(of:$0) }.count != 1
        }
    }

    static func selectedIndex(in peers: [NetworkPeer], matching selected: NetworkPeer) -> Int? {
        if let exact = peers.firstIndex(where: { $0.id == selected.id || $0.endpoint == selected.endpoint }) { return exact }
        let aliases = peers.indices.filter { peers[$0].isDiscoveryAlias(of:selected) }
        return aliases.count == 1 ? aliases[0] : nil
    }
}

/// Direct TCP + Bonjour mDNS + UDP beacon + fast LAN probe transport for Windows peers.
final class NetworkTransport {
    var onExchangeSession: (([String:Any], NWEndpoint, String) -> Void)?
    var onMessage: (([String: Any]) -> Void)?
    var onFailure: ((String) -> Void)?
    var onStatus: ((String) -> Void)?

    private let queue = DispatchQueue(label: "mactab.inputshare.net", qos: .userInteractive)
    private var connection: NWConnection?
    private var generation = 0
    private var buffer = Data()
    private var timer: DispatchSourceTimer?
    private var heartbeatGeneration = 0
    private var pendingSends = 0
    private var pingID: UInt64 = 0
    private var fastPing = false
    private var peerFingerprint = ""
    private var pendingAuthorizationKey = ""

    private static var browser: NWBrowser?
    private static var bonjourPeers: [NetworkPeer] = []
    private static var lanPeers: [NetworkPeer] = []
    private static var listeners: [UUID: ([NetworkPeer]) -> Void] = [:]
    private static var udpSocket: Int32 = -1
    private static var udpStarted = false
    private static var scanInFlight = false
    private static var lastScanAt: Date = .distantPast

    @discardableResult
    static func startDiscovery(onChange: @escaping ([NetworkPeer]) -> Void) -> UUID {
        let token = UUID()
        listeners[token] = onChange
        startBonjourIfNeeded()
        startUDPListenerIfNeeded()
        probeLANPeers(force: false)
        onChange(currentPeers())
        return token
    }

    static func refreshDiscovery() {
        startBonjourIfNeeded()
        startUDPListenerIfNeeded()
        sendUDPDiscover()
        probeLANPeers(force: true)
    }

    static func currentPeers() -> [NetworkPeer] {
        if DesktopBuild.standalone { return NetworkPeer.desktopPeers(lanPeers + bonjourPeers) }
        // Prefer direct hostPort peers when same host/name exists so reconnects are instant.
        var combined = lanPeers
        for b in bonjourPeers {
            if !combined.contains(where: { $0.name == b.name }) {
                combined.append(b)
            }
        }
        return combined
    }

    private static func notifyListeners() {
        let peers = currentPeers()
        for cb in listeners.values {
            cb(peers)
        }
    }

    private static func startBonjourIfNeeded() {
        if browser != nil { return }
        // Windows agents are never reachable over AWDL; browsing peer-to-peer would only wake
        // the Wi-Fi radio's AWDL channel hopping and disturb the input link.
        let params = NWParameters.tcp
        params.includePeerToPeer = false
        let b = NWBrowser(for: .bonjour(type: "_mactab-input._tcp", domain: nil), using: params)
        b.browseResultsChangedHandler = { results, _ in
            let peers: [NetworkPeer] = results.compactMap { result in
                guard case .service(let name, let type, let domain, _) = result.endpoint else { return nil }
                return NetworkPeer(
                    id: "bonjour:\(name):\(type):\(domain)",
                    name: name,
                    endpoint: .bonjour(name: name, type: type, domain: domain)
                )
            }
            DispatchQueue.main.async {
                bonjourPeers = peers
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

    private static func startUDPListenerIfNeeded() {
        guard !udpStarted else { return }
        udpStarted = true
        DispatchQueue.global(qos: .utility).async {
            let fd = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP)
            guard fd >= 0 else { return }
            var yes: Int32 = 1
            setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &yes, socklen_t(MemoryLayout<Int32>.size))
            setsockopt(fd, SOL_SOCKET, SO_REUSEPORT, &yes, socklen_t(MemoryLayout<Int32>.size))
            setsockopt(fd, SOL_SOCKET, SO_BROADCAST, &yes, socklen_t(MemoryLayout<Int32>.size))

            var addr = sockaddr_in()
            addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            addr.sin_family = sa_family_t(AF_INET)
            addr.sin_port = in_port_t(49201).bigEndian
            addr.sin_addr = in_addr(s_addr: INADDR_ANY.bigEndian)

            let bound = withUnsafePointer(to: &addr) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                    Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
                }
            }
            guard bound == 0 else {
                close(fd)
                return
            }
            udpSocket = fd
            sendUDPDiscover()

            var buf = [UInt8](repeating: 0, count: 1024)
            while true {
                var src = sockaddr_in()
                var srcLen = socklen_t(MemoryLayout<sockaddr_in>.size)
                let n = withUnsafeMutablePointer(to: &src) {
                    $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                        recvfrom(fd, &buf, buf.count, 0, $0, &srcLen)
                    }
                }
                if n <= 0 { break }
                let data = Data(bytes: buf, count: n)
                guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                      obj["service"] as? String == "mactab-input",
                      let portNum = (obj["port"] as? NSNumber)?.uint16Value else { continue }
                let host = String(cString: inet_ntoa(src.sin_addr))
                let name = (obj["name"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "Windows PC"
                let peer = NetworkPeer(id: "host:\(host):\(portNum)", name: name, endpoint: .hostPort(host: host, port: portNum))
                DispatchQueue.main.async {
                    upsertLanPeer(peer)
                }
            }
        }
    }

    private static func sendUDPDiscover() {
        let fd = udpSocket
        guard fd >= 0 else { return }
        DispatchQueue.global(qos: .utility).async {
            var bcast = sockaddr_in()
            bcast.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            bcast.sin_family = sa_family_t(AF_INET)
            bcast.sin_port = in_port_t(49201).bigEndian
            bcast.sin_addr = in_addr(s_addr: INADDR_BROADCAST.bigEndian)
            let msg = Array("MACTAB_DISCOVER".utf8)
            withUnsafePointer(to: &bcast) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                    _ = sendto(fd, msg, msg.count, 0, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
                }
            }
        }
    }

    private static func upsertLanPeer(_ peer: NetworkPeer) {
        if let idx = lanPeers.firstIndex(where: { $0.id == peer.id }) {
            if lanPeers[idx] == peer { return }
            lanPeers[idx] = peer
        } else {
            lanPeers.append(peer)
        }
        notifyListeners()
    }

    /// Probes active /24 local IPv4 subnets on TCP 49200 so even already-running Windows agents are auto-discovered.
    static func probeLANPeers(force: Bool) {
        // Discovery never opens an input session or interferes with an existing
        // agent. New desktop peers advertise through Bonjour and UDP beacons.
        if DesktopBuild.standalone { return }
        guard !scanInFlight else { return }
        if !force && Date().timeIntervalSince(lastScanAt) < 4.0 { return }
        scanInFlight = true
        lastScanAt = Date()

        DispatchQueue.global(qos: .utility).async {
            defer {
                DispatchQueue.main.async { scanInFlight = false }
            }
            let prefixes = localIPv4Prefixes()
            var candidates: [String] = []
            for (prefix, selfOctet) in prefixes {
                for last in 1...254 where last != selfOctet {
                    candidates.append("\(prefix).\(last)")
                }
            }
            guard !candidates.isEmpty else { return }

            let lock = NSLock()
            var found: [NetworkPeer] = []
            let group = DispatchGroup()
            let sem = DispatchSemaphore(value: 64)

            for ip in candidates {
                sem.wait()
                group.enter()
                DispatchQueue.global(qos: .utility).async {
                    defer { sem.signal(); group.leave() }
                    if let peer = probeSingleHost(host: ip, port: 49200) {
                        lock.lock()
                        found.append(peer)
                        lock.unlock()
                    }
                }
            }
            group.wait()

            DispatchQueue.main.async {
                for p in found {
                    upsertLanPeer(p)
                }
            }
        }
    }

    private static func localIPv4Prefixes() -> [(prefix: String, selfOctet: Int)] {
        var result: [(String, Int)] = []
        var ifaddr: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifaddr) == 0, let first = ifaddr else { return result }
        defer { freeifaddrs(first) }

        var ptr: UnsafeMutablePointer<ifaddrs>? = first
        while let current = ptr {
            let flags = Int32(current.pointee.ifa_flags)
            if (flags & IFF_UP) != 0, (flags & IFF_LOOPBACK) == 0,
               let addr = current.pointee.ifa_addr, addr.pointee.sa_family == UInt8(AF_INET) {
                var hostBuf = [CChar](repeating: 0, count: Int(NI_MAXHOST))
                if getnameinfo(addr, socklen_t(addr.pointee.sa_len), &hostBuf, socklen_t(hostBuf.count), nil, 0, NI_NUMERICHOST) == 0 {
                    let ip = String(cString: hostBuf)
                    let parts = ip.split(separator: ".").compactMap { Int($0) }
                    if parts.count == 4, !(parts[0] == 169 && parts[1] == 254) {
                        let prefix = "\(parts[0]).\(parts[1]).\(parts[2])"
                        if !result.contains(where: { $0.0 == prefix }) {
                            result.append((prefix, parts[3]))
                        }
                    }
                }
            }
            ptr = current.pointee.ifa_next
        }
        return result
    }

    private static func probeSingleHost(host: String, port: UInt16) -> NetworkPeer? {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { return nil }
        defer { close(fd) }

        let oldFlags = fcntl(fd, F_GETFL, 0)
        _ = fcntl(fd, F_SETFL, oldFlags | O_NONBLOCK)

        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = port.bigEndian
        guard inet_pton(AF_INET, host, &addr.sin_addr) == 1 else { return nil }

        let res = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        if res != 0 && errno != EINPROGRESS { return nil }

        var pfd = pollfd(fd: fd, events: Int16(POLLOUT), revents: 0)
        let pr = poll(&pfd, 1, 220)
        guard pr > 0, (pfd.revents & Int16(POLLOUT)) != 0 else { return nil }

        var errVal: Int32 = 0
        var errLen = socklen_t(MemoryLayout<Int32>.size)
        getsockopt(fd, SOL_SOCKET, SO_ERROR, &errVal, &errLen)
        guard errVal == 0 else { return nil }

        // Restore blocking with short recv timeout to read hello metadata (deviceName)
        _ = fcntl(fd, F_SETFL, oldFlags)
        var tv = timeval(tv_sec: 0, tv_usec: 350_000)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

        let hello = Array("{\"type\":\"hello\",\"protocol\":1}\n".utf8)
        _ = hello.withUnsafeBytes { Darwin.send(fd, $0.baseAddress, hello.count, 0) }

        var buf = [UInt8](repeating: 0, count: 2048)
        let n = Darwin.recv(fd, &buf, buf.count, 0)
        guard n > 0 else { return nil }
        let raw = Data(bytes: buf, count: n)
        guard let lineEnd = raw.firstIndex(of: 10),
              let obj = try? JSONSerialization.jsonObject(with: raw.prefix(upTo: lineEnd)) as? [String: Any],
              obj["type"] as? String == "hello",
              obj["nativeCursor"] as? Bool == true else { return nil }
        let name = (obj["deviceName"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "Windows PC"
        return NetworkPeer(id: "host:\(host):\(port)", name: name, endpoint: .hostPort(host: host, port: port))
    }

    func start(peer: NetworkPeer, token: String = "") {
        queue.async {
            self.cleanup()
            self.generation += 1
            let g = self.generation

            self.status("\(peer.name)에 네트워크 연결 중")

            let nwEndpoint: NWEndpoint
            switch peer.endpoint {
            case .bonjour(let name, let type, let domain):
                nwEndpoint = .service(name: name, type: type, domain: domain, interface: nil)
            case .hostPort(let host, let port):
                guard let nwPort = NWEndpoint.Port(rawValue: port) else {
                    self.fail("잘못된 포트 번호입니다: \(port)", generation: g)
                    return
                }
                nwEndpoint = .hostPort(host: NWEndpoint.Host(host), port: nwPort)
            }

            let tcp = NWProtocolTCP.Options()
            tcp.noDelay = true
            tcp.enableKeepalive = true
            let tls = NWProtocolTLS.Options()
            sec_protocol_options_set_min_tls_protocol_version(tls.securityProtocolOptions, .TLSv13)
            sec_protocol_options_set_verify_block(tls.securityProtocolOptions, { [weak self] _, trust, complete in
                guard let self, self.generation == g else { complete(false); return }
                let native = sec_trust_copy_ref(trust).takeRetainedValue()
                guard let certificate = (SecTrustCopyCertificateChain(native) as? [SecCertificate])?.first else { complete(false); return }
                let data = SecCertificateCopyData(certificate) as Data
                self.peerFingerprint = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
                // No secret or input is sent until the user verifies this exact
                // certificate fingerprint in authorize() below.
                complete(true)
            }, self.queue)
            let params = NWParameters(tls: tls, tcp: tcp)
            let conn = NWConnection(to: nwEndpoint, using: params)
            self.connection = conn

            conn.stateUpdateHandler = { [weak self] state in
                guard let self, self.generation == g else { return }
                switch state {
                case .ready:
                    let fingerprint = self.peerFingerprint
                    DispatchQueue.main.async {
                        guard self.queue.sync(execute: { self.generation == g }) else { return }
                        let authorized: (String?) -> Void = { key in
                            self.queue.async {
                                guard self.generation == g else {return}
                                guard let key else {self.fail("연결 확인을 취소했습니다",generation:g);return}
                                self.pendingAuthorizationKey = key
                                self.sendNow(["type": "hello", "protocol": 2, "token": key, "deviceId":ExchangeBroker.peerID], generation:g)
                                self.receive(conn,generation:g);self.startHeartbeat(generation:g)
                            }
                        }
                        if !token.isEmpty {authorized(token)}
                        else {DesktopTrust.authorize(peer:peer,fingerprint:fingerprint,isCurrent:{self.queue.sync {self.generation == g}},completion:authorized)}
                    }
                case .failed(let err):
                    self.fail(Self.connectionFailure(err), generation: g)
                case .waiting(let err):
                    self.fail(Self.connectionFailure(err),generation:g)
                default:
                    break
                }
            }
            conn.start(queue: self.queue)
            self.queue.asyncAfter(deadline:.now()+8) { [weak self,weak conn] in
                guard let self,let conn,self.generation == g else{return}
                switch conn.state {
                case .ready,.cancelled,.failed: return
                default: self.fail("Windows 입력 공유 앱에 연결할 수 없습니다. Windows에서 실행 창이 켜져 있는지 확인하세요.",generation:g)
                }
            }
        }
    }

    private static func connectionFailure(_ error:NWError) -> String {
        if case .posix(let code) = error, code == .ETIMEDOUT || code == .ECONNREFUSED || code == .EHOSTUNREACH {
            return "Windows 입력 공유 앱에 연결할 수 없습니다. Windows에서 실행 창과 네트워크를 확인하세요."
        }
        return "Windows 연결이 끊겼습니다. 실행 창과 네트워크를 확인하세요."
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

    func stop() {
        queue.async {
            self.generation += 1
            self.cleanup()
        }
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
            pendingSends += 1
            c.send(content: data, completion: .contentProcessed { [weak self] error in
                guard let self, self.generation == g else { return }
                self.pendingSends -= 1
                if let error { self.fail(error.localizedDescription, generation: g) }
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
                        self.fail("상대 PC에서 잘못된 입력 상태를 받았습니다.", generation: g)
                        return
                    }
                    if object["type"] as? String == "ping" {
                        self.sendNow(["type": "pong", "id": object["id"] ?? 0], generation: g)
                    }
                    if object["reason"] as? String == "invalid_token" { DesktopTrust.forgetKey(self.peerFingerprint) }
                    if object["type"] as? String == "hello", object["nativeCursor"] as? Bool == true, (object["protocol"] as? NSNumber)?.intValue == 2 {
                        DesktopTrust.rememberValidated(self.pendingAuthorizationKey,fingerprint:self.peerFingerprint)
                        self.pendingAuthorizationKey = ""
                    }
                    let endpoint = c.currentPath?.remoteEndpoint ?? c.endpoint
                    let fingerprint = self.peerFingerprint
                    DispatchQueue.main.async {
                        guard self.queue.sync(execute: { self.generation == g }) else { return }
                        self.onMessage?(object)
                        if DesktopBuild.standalone, object["type"] as? String == "hello" {
                            self.onExchangeSession?(object,endpoint,fingerprint)
                        }
                    }
                }
                if self.buffer.count > 8192 {
                    self.fail("입력 상태 메시지 크기 초과", generation: g)
                    return
                }
            }
            if let error {
                self.fail(error.localizedDescription, generation: g)
            } else if done {
                self.fail("상대 PC 입력 연결이 종료됐습니다.", generation: g)
            } else {
                self.receive(c, generation: g)
            }
        }
    }

    private func startHeartbeat(generation g: Int) {
        heartbeatGeneration = g
        scheduleHeartbeat(generation: g)
    }

    private func scheduleHeartbeat(generation g: Int) {
        guard self.generation == g else { return }
        timer?.cancel()
        let intervalMs = fastPing ? 100 : 1000
        let leewayMs = fastPing ? 10 : 100
        let t = DispatchSource.makeTimerSource(queue: queue)
        timer = t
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
        generation += 1
        cleanup()
        DispatchQueue.main.async { self.onFailure?(message) }
    }

    private func status(_ text: String) {
        DispatchQueue.main.async { self.onStatus?(text) }
    }

    private func cleanup() {
        pendingAuthorizationKey = ""
        timer?.cancel()
        timer = nil
        connection?.cancel()
        connection = nil
        buffer.removeAll()
        pendingSends = 0
        fastPing = false
    }
}
