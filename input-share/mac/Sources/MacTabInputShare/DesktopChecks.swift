import Foundation
import InputShareCore

enum DesktopChecks {
    static func run() {
        var shortcuts = DesktopShortcutMapping()
        precondition(shortcuts.macToWindows(8,tab:false,enabled:true) == 1) // Cmd+C → Ctrl+C
        precondition(shortcuts.macToWindows(8,tab:true,enabled:true) == 4)
        precondition(shortcuts.macToWindows(8,tab:false,enabled:true) == 4) // Tab-up still holds Alt
        precondition(shortcuts.macToWindows(0,tab:false,enabled:true) == 0)
        precondition(shortcuts.windowsToMac([1,0,6,0,0,0,0,0],enabled:true)[0] == 8)
        precondition(shortcuts.windowsToMac([4,0,0x2b,0,0,0,0,0],enabled:true)[0] == 8)
        precondition(shortcuts.windowsToMac([4,0,0,0,0,0,0,0],enabled:true)[0] == 8)
        precondition(shortcuts.windowsToMac([0,0,0,0,0,0,0,0],enabled:true)[0] == 0)
        precondition(shortcuts.windowsToMac([4,0,80,0,0,0,0,0],enabled:true)[0] == 4)
        precondition(shortcuts.windowsToMac([1,0,6,0,0,0,0,0],enabled:false)[0] == 1)

        let bonjour = NetworkPeer(id:"bonjour:desktop",name:"이한울데스크탑",endpoint:.bonjour(name:"이한울데스크탑",type:"_mactab-input._tcp",domain:"local."))
        let direct = NetworkPeer(id:"host:192.168.0.129:49200",name:"이한울데스크탑",endpoint:.hostPort(host:"192.168.0.129",port:49200))
        let menu = NetworkPeer.desktopPeers([direct,bonjour,bonjour])
        precondition(menu == [direct])
        precondition(NetworkPeer.selectedIndex(in:menu,matching:bonjour) == 0)
        let qualified = NetworkPeer(id:"bonjour:qualified",name:bonjour.name,endpoint:.bonjour(name:bonjour.name,type:"_mactab-input._tcp.",domain:"local."))
        precondition(NetworkPeer.desktopPeers([qualified,direct]) == [direct])
        let other = NetworkPeer(id:"host:192.168.0.130:49200",name:direct.name,endpoint:.hostPort(host:"192.168.0.130",port:49200))
        precondition(NetworkPeer.desktopPeers([direct,other]).count == 2)
        precondition(NetworkPeer.desktopPeers([direct,other,bonjour]).count == 3)
        let unconnected = ShareController(preview:true)
        unconnected.selectedPeer = nil
        precondition(unconnected.targetDisplayName == "Windows PC")
        var paste = PasteShortcutGate(), requests = 0
        let held: [UInt8] = [1,0,0x19,0,0,0,0,0]
        precondition(!paste.filter(held,modifierMask:0x11,prepare:{requests += 1; return true}).dropFirst(2).contains(0x19))
        precondition(!paste.filter(held,modifierMask:0x11,prepare:{requests += 1; return true}).dropFirst(2).contains(0x19) && requests == 1 && paste.isHeld)
        _ = paste.filter(Array(repeating:0,count:8),modifierMask:0x11,prepare:{false})
        precondition(!paste.isHeld)
        let connectedOnly = ShareController(preview:true,desktopConfiguredPreview:false)
        precondition(!connectedOnly.desktopInputReady)
        precondition(connectedOnly.desktopSummary.contains("화면 사용 방식"))
        var incoming = IncomingControl()
        precondition(incoming.enter(epoch: 4))
        precondition(incoming.input(epoch: 4, sequence: 1))
        precondition(!incoming.input(epoch: 3, sequence: 2))
        precondition(!incoming.input(epoch: 4, sequence: 1))
        incoming.leave()
        precondition(!incoming.input(epoch: 4, sequence: 2))
        precondition(!incoming.enter(epoch: 4))
        precondition(incoming.enter(epoch: 5))
        incoming.reconnect()
        precondition(incoming.enter(epoch: 1))

        let book = MacScreen(id: 1001, bounds: Rect(0, 1080, 1512, 982), name: "MacBook",
                             widthMM: 302, heightMM: 196, builtin: true)
        let dell = MacScreen(id: 1002, bounds: Rect(0, 0, 1920, 1080), name: "AW2525HM",
                             widthMM: 543, heightMM: 302, builtin: false)
        let lg = RemoteMonitor(id: "LG", name: "LG 27GP850", x: 0, y: 0, width: 2560, height: 1440,
                               dpi: 96, isPrimary: false, devicePath: "LG", model: "27GP850", widthMM: 598, heightMM: 336)
        let winDell = RemoteMonitor(id: "DELL", name: "AW2525HM", x: 2560, y: 0, width: 1920, height: 1080,
                                    dpi: 96, isPrimary: true, devicePath: "DELL", model: "AW2525HM", widthMM: 543, heightMM: 302)
        let laptop = FreeArrangement.desktop(macScreens: [book], winMonitors: [lg, winDell], profile: .laptop)
        let laptopBridges = laptop.bridges()
        precondition(laptopBridges.count == 1)
        precondition(laptopBridges[0].macScreenID == book.id && laptopBridges[0].macEdge == .top)
        precondition(laptopBridges[0].winMonitor.id == "DELL" && laptopBridges[0].winEdge == .bottom)
        let clamshell = FreeArrangement.desktop(macScreens: [dell], winMonitors: [lg], profile: .external)
        precondition(clamshell.bridges().count == 1)
        precondition(clamshell.bridges()[0].macScreenID == dell.id && clamshell.bridges()[0].macEdge == .left)
        let open = FreeArrangement.desktop(macScreens: [dell, book], winMonitors: [lg], profile: .external)
        precondition(open.nodes.filter(\.isMac).count == 2)
        precondition(open.bridges().allSatisfy { $0.macScreenID == dell.id })
        precondition(!DesktopProfile.independent.sharesInput && DesktopProfile.laptop.sharesInput && DesktopProfile.external.sharesInput)
        precondition(DesktopProfile.forInput(0x11,hasBuiltin:true,independent:false) == .external)
        precondition(DesktopProfile.forInput(0x0f,hasBuiltin:true,independent:false) == .laptop)
        precondition(DesktopProfile.forInput(0x0f,hasBuiltin:false,independent:false) == .independent)
        precondition(DesktopProfile.forInput(0x0f,hasBuiltin:true,independent:true) == .independent)
        precondition(DesktopProfile.forInput(0xff,hasBuiltin:true,independent:false) == nil)
        precondition(DesktopProfile.forInput(0x12,hasBuiltin:true,independent:false) == nil)
        precondition(DesktopProfile.forInput(0x12,hasBuiltin:true,independent:false,macInput:0x12) == .external)
        let origins = MacWorkspaceDisplays.origins(targetWidth:1920,targetHeight:1080,builtinWidth:1512)
        precondition(origins.0 == .zero && origins.1 == CGPoint(x:204,y:1080))
        precondition(MacWorkspaceDisplays.origins(targetWidth:1920,targetHeight:1080,builtinWidth:nil).1 == nil)
        let payload = open.bridges()[0].toPayload()
        precondition(payload["macScreenId"] as? UInt32 == dell.id)
        print("PASS: desktop ownership, stale packets, reconnect, laptop, clamshell, open external, independent mode, physical-screen routing, deferred paste release")
    }
}
