import AppKit
import CoreGraphics

enum DesktopBuild {
    #if DESKTOP_INPUT_SHARE
    static let standalone = true
    static let settingsDomain = "com.androidmac.mactab.desktop-inputshare.settings"
    #else
    static let standalone = false
    static let settingsDomain = "com.androidmac.mactab.inputshare.settings"
    #endif
}

enum DesktopProfile: String, CaseIterable {
    case independent, laptop, external
    var title: String {
        switch self {
        case .independent: return "Windows 듀얼 · Mac 따로 사용"
        case .laptop: return "Windows 듀얼 · 맥북과 입력 공유"
        case .external: return "Dell에서 Mac 사용 · 맥북 열림/클램쉘"
        }
    }
    var sharesInput: Bool { self != .independent }
    static func forInput(_ input: UInt32, hasBuiltin: Bool, independent: Bool, macInput: UInt32 = 0x11) -> DesktopProfile? {
        if input == macInput { return .external }
        if input == 0x0f { return independent || !hasBuiltin ? .independent : .laptop }
        return nil
    }
}

/// Changes only this process's display arrangement. A hidden HDMI display mirrors
/// the built-in screen while Dell shows DP, so no invisible Mac workspace remains.
final class MacWorkspaceDisplays {
    private struct Original {
        let id: CGDirectDisplayID
        let bounds: CGRect
        let mirror: CGDirectDisplayID
        let mode: CGDisplayMode?
    }
    private var originals: [Original] = []
    private(set) var applied: DesktopProfile?
    private func displays() throws -> [CGDirectDisplayID] {
        var ids = [CGDirectDisplayID](repeating: 0, count: 32)
        var count: UInt32 = 0
        guard CGGetOnlineDisplayList(UInt32(ids.count), &ids, &count) == .success else {
            throw ShareError.message("Mac 화면 목록을 읽지 못했습니다")
        }
        return Array(ids.prefix(Int(count)))
    }
    var hasBuiltin: Bool {
        (try? displays().contains { CGDisplayIsBuiltin($0) != 0 && CGDisplayIsActive($0) != 0 }) ?? false
    }
    var hasExternal: Bool { (try? displays().contains { CGDisplayIsBuiltin($0) == 0 }) ?? false }
    func apply(_ profile: DesktopProfile) throws {
        let ids = try displays()
        let external = ids.filter { CGDisplayIsBuiltin($0) == 0 }
        let dell = external.filter { CGDisplayVendorNumber($0) == 0x10ac }
        guard let target = dell.count == 1 ? dell.first : (external.count == 1 ? external.first : nil) else {
            if external.isEmpty { applied = profile; return }
            throw ShareError.message("Mac에 연결된 외부 화면이 여러 개입니다. 공유할 Dell 화면을 확인하세요")
        }
        if originals.isEmpty {
            originals = ids.map { Original(id: $0, bounds: CGDisplayBounds($0), mirror: CGDisplayMirrorsDisplay($0), mode: CGDisplayCopyDisplayMode($0)) }
        }
        let builtin = ids.first { CGDisplayIsBuiltin($0) != 0 && CGDisplayIsActive($0) != 0 }
        let desiredMirror = profile == .external ? kCGNullDirectDisplay : (builtin ?? kCGNullDirectDisplay)
        let targetOriginal = originals.first { $0.id == target }
        let builtinOriginal = builtin.flatMap { id in originals.first { $0.id == id } }
        let targetWidth = Double(targetOriginal?.mode?.width ?? Int(CGDisplayBounds(target).width))
        let targetHeight = Double(targetOriginal?.mode?.height ?? Int(CGDisplayBounds(target).height))
        let bookWidth = builtin.map { id in Double(builtinOriginal?.mode?.width ?? Int(CGDisplayBounds(id).width)) }
        let origins = Self.origins(targetWidth:targetWidth,targetHeight:targetHeight,builtinWidth:bookWidth)
        let originsMatch: Bool
        if profile == .external {
            originsMatch = CGDisplayBounds(target).origin == origins.0 &&
                (builtin == nil || CGDisplayBounds(builtin!).origin == origins.1)
        } else {
            originsMatch = builtin == nil || CGDisplayBounds(builtin!).origin == .zero
        }
        if CGDisplayMirrorsDisplay(target) == desiredMirror && originsMatch { applied = profile; return }
        if profile != .external, builtin == nil {
            // A closed MacBook has no local screen to mirror. Input remains local
            // and disabled; do not turn off its only physical display.
            applied = profile
            return
        }
        var configuration: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&configuration) == .success, let configuration else {
            throw ShareError.message("Mac 화면 구성을 시작하지 못했습니다")
        }
        var error = CGError.success
        if let builtin { error = CGConfigureDisplayMirrorOfDisplay(configuration, builtin, kCGNullDirectDisplay) }
        if error == .success { error = CGConfigureDisplayMirrorOfDisplay(configuration, target, profile == .external ? kCGNullDirectDisplay : builtin!) }
        if profile == .external && error == .success {
            if let mode = targetOriginal?.mode { error = CGConfigureDisplayWithDisplayMode(configuration,target,mode,nil) }
            if error == .success { error = CGConfigureDisplayOrigin(configuration,target,0,0) }
            if error == .success, let builtin, let point = origins.1 {
                if let mode = builtinOriginal?.mode { error = CGConfigureDisplayWithDisplayMode(configuration,builtin,mode,nil) }
                if error == .success { error = CGConfigureDisplayOrigin(configuration,builtin,Int32(point.x),Int32(point.y)) }
            }
        } else if error == .success, let builtin {
            if let mode = builtinOriginal?.mode { error = CGConfigureDisplayWithDisplayMode(configuration,builtin,mode,nil) }
            if error == .success { error = CGConfigureDisplayOrigin(configuration,builtin,0,0) }
        }
        guard error == .success else {
            CGCancelDisplayConfiguration(configuration)
            throw ShareError.message("Mac 화면 배치 변경을 적용하지 못했습니다")
        }
        guard CGCompleteDisplayConfiguration(configuration, .forAppOnly) == .success else {
            throw ShareError.message("Mac 화면 구성 적용에 실패했습니다")
        }
        applied = profile
    }
    static func origins(targetWidth: Double, targetHeight: Double, builtinWidth: Double?) -> (CGPoint, CGPoint?) {
        (.zero, builtinWidth.map { CGPoint(x:(targetWidth-$0)/2,y:targetHeight) })
    }
    func restore() {
        guard !originals.isEmpty else { return }
        var ref: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&ref) == .success, let ref else { return }
        for item in originals where CGDisplayIsOnline(item.id) != 0 {
            _ = CGConfigureDisplayMirrorOfDisplay(ref,item.id,kCGNullDirectDisplay)
        }
        for item in originals where CGDisplayIsOnline(item.id) != 0 {
            _ = CGConfigureDisplayMirrorOfDisplay(ref, item.id, item.mirror)
            if let mode = item.mode { _ = CGConfigureDisplayWithDisplayMode(ref, item.id, mode, nil) }
            _ = CGConfigureDisplayOrigin(ref, item.id, Int32(item.bounds.origin.x), Int32(item.bounds.origin.y))
        }
        _ = CGCompleteDisplayConfiguration(ref, .forAppOnly)
        originals.removeAll()
    }
}
