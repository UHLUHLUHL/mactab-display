import Foundation
import InputShareCore

enum DesktopChecks {
    static func run() {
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
        precondition(DesktopProfile.forInput(0x12,hasBuiltin:true,independent:false) == .external)
        precondition(DesktopProfile.forInput(0x0f,hasBuiltin:true,independent:false) == .laptop)
        precondition(DesktopProfile.forInput(0x0f,hasBuiltin:false,independent:false) == .independent)
        precondition(DesktopProfile.forInput(0x0f,hasBuiltin:true,independent:true) == .independent)
        precondition(DesktopProfile.forInput(0xff,hasBuiltin:true,independent:false) == nil)
        let origins = MacWorkspaceDisplays.origins(targetWidth:1920,targetHeight:1080,builtinWidth:1512)
        precondition(origins.0 == .zero && origins.1 == CGPoint(x:204,y:1080))
        precondition(MacWorkspaceDisplays.origins(targetWidth:1920,targetHeight:1080,builtinWidth:nil).1 == nil)
        let payload = open.bridges()[0].toPayload()
        precondition(payload["macScreenId"] as? UInt32 == dell.id)
        print("PASS: desktop ownership, stale packets, reconnect, laptop, clamshell, open external, independent mode, physical-screen routing")
    }
}
