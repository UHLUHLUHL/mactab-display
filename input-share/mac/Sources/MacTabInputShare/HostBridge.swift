import AppKit
import Foundation

struct InputShareStatusSnapshot: Codable, Equatable {
    let pid: Int32
    let enabled: Bool
    let ready: Bool
    let remote: Bool
    let hasPermission: Bool
    let hasTrackpadPermission: Bool
    let deviceCount: Int?
    let deviceLabel: String?
    var transport: String? = nil
    var transportReason: String? = nil
    var tabletFingerprint: String? = nil
    var allowDirectRecovery = false
    let state: String
    let status: String
    var updatedAt: Double

    static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.pid == rhs.pid &&
            lhs.enabled == rhs.enabled &&
            lhs.ready == rhs.ready &&
            lhs.remote == rhs.remote &&
            lhs.hasPermission == rhs.hasPermission &&
            lhs.hasTrackpadPermission == rhs.hasTrackpadPermission &&
            lhs.deviceCount == rhs.deviceCount &&
            lhs.deviceLabel == rhs.deviceLabel &&
            lhs.transport == rhs.transport && lhs.transportReason == rhs.transportReason &&
            lhs.tabletFingerprint == rhs.tabletFingerprint && lhs.allowDirectRecovery == rhs.allowDirectRecovery &&
            lhs.state == rhs.state &&
            lhs.status == rhs.status
    }
}

/// Optional URL-scheme trigger & status file bridge so the host MacTab menu bar app can launch/inspect Input Share cleanly.
final class HostBridge {
    private let controller: ShareController
    private var lastSnapshot: InputShareStatusSnapshot?
    private static let statusURL: URL = {
        let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Application Support", isDirectory: true)
        return support.appendingPathComponent("MacTab", isDirectory: true).appendingPathComponent("input-share-status.json")
    }()

    init(controller: ShareController) {
        self.controller = controller
    }

    func publish(force: Bool = false) {
        let snap = currentSnapshot()
        if !force, lastSnapshot == snap { return }
        lastSnapshot = snap
        write(snap)
    }

    func markStopped(status: String = "입력 공유가 종료됐습니다") {
        let snap = InputShareStatusSnapshot(
            pid: 0,
            enabled: false,
            ready: false,
            remote: false,
            hasPermission: controller.hasPermission,
            hasTrackpadPermission: controller.hasTrackpadPermission,
            deviceCount: controller.lastDiscoveredCount,
            deviceLabel: nil,
            state: "stopped",
            status: status,
            updatedAt: Date().timeIntervalSince1970
        )
        lastSnapshot = snap
        write(snap)
    }

    /// Returns true if the URL asks to keep the window in the background on cold launch.
    @discardableResult
    func handle(urls: [URL], showWindow: @escaping () -> Void, refreshDevices: @escaping () -> Void, quit: @escaping () -> Void) -> Bool {
        var suppressWindow = false
        for url in urls {
            guard url.scheme?.lowercased() == "mactab-inputshare" else { continue }
            let action = (url.host?.isEmpty == false ? url.host : nil)
                ?? url.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
            let query = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? []
            let background = query.first(where: { $0.name == "background" })?.value == "1"
            let device = query.first(where: { $0.name == "device" })?.value
            let direct = query.first(where: { $0.name == "direct" })?.value == "1"
            switch action.lowercased() {
            case "start":
                if background && controller.hasPermission {
                    suppressWindow = true
                } else {
                    showWindow()
                }
                controller.connectPreferred(preferredModel: device, preferDirectHandoff: direct)
                refreshDevices()
            case "show":
                showWindow()
                refreshDevices()
            case "return":
                suppressWindow = true
                controller.returnToMac(reason: "Mac으로 돌아왔습니다")
                publish(force: true)
            case "stop":
                suppressWindow = true
                controller.stop(manual: true)
                publish(force: true)
            case "quit":
                suppressWindow = true
                quit()
            default:
                break
            }
        }
        return suppressWindow
    }

    private func currentSnapshot() -> InputShareStatusSnapshot {
        let state: String
        if !controller.enabled {
            state = controller.lastFailureKind ?? "stopped"
        } else if controller.ready && !controller.hasPermission {
            state = "need_permission"
        } else if controller.ready {
            state = "ready"
        } else if let failure = controller.lastFailureKind {
            state = failure
        } else {
            state = "starting"
        }
        return InputShareStatusSnapshot(
            pid: ProcessInfo.processInfo.processIdentifier,
            enabled: controller.enabled,
            ready: controller.ready,
            remote: controller.isRemote,
            hasPermission: controller.hasPermission,
            hasTrackpadPermission: controller.hasTrackpadPermission,
            deviceCount: controller.lastDiscoveredCount,
            deviceLabel: controller.activeDeviceLabel,
            transport: controller.activeTransport,
            transportReason: controller.transportReason,
            tabletFingerprint: controller.tabletFingerprint,
            allowDirectRecovery: controller.allowDirectRecovery,
            state: state,
            status: controller.status,
            updatedAt: Date().timeIntervalSince1970
        )
    }

    private func write(_ snap: InputShareStatusSnapshot) {
        let url = Self.statusURL
        do {
            try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
            let data = try JSONEncoder().encode(snap)
            try data.write(to: url, options: .atomic)
        } catch {
            HandoffTrace.write("host-bridge write failed: \(error.localizedDescription)")
        }
    }
}
