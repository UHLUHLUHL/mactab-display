import AppKit

/// Read-only picture of the selected desk configuration; it is not another settings editor.
final class DesktopDeskView: NSView {
    private var profile: DesktopProfile = .external
    private var hasBuiltin = false
    func configure(profile:DesktopProfile,hasBuiltin:Bool) {
        guard self.profile != profile || self.hasBuiltin != hasBuiltin else{return}
        self.profile = profile;self.hasBuiltin = hasBuiltin;needsDisplay = true
    }
    override func draw(_ dirtyRect:NSRect) {
        let width = bounds.width
        let showBook = hasBuiltin || profile == .laptop
        let boxWidth = min(248,width*0.39)
        let y:CGFloat = showBook ? 82 : 46
        let left = NSRect(x:8,y:y,width:boxWidth,height:64)
        let right = NSRect(x:width-boxWidth-8,y:y,width:boxWidth,height:64)
        screen(left,name:"LG 27GP850",owner:"Windows",color:.systemBlue)
        screen(right,name:"Dell AW2525HM",owner:profile == .external ? "Mac" : "Windows",color:profile == .external ? .systemGreen : .systemBlue)
        if profile == .external {text("↔",in:NSRect(x:left.maxX,y:y+18,width:right.minX-left.maxX,height:32),size:24,color:.secondaryLabelColor)}
        if showBook {
            let book = NSRect(x:right.midX-80,y:0,width:160,height:54)
            screen(book,name:"MacBook",owner:profile == .independent ? "별도 사용" : "Mac",color:profile == .independent ? .secondaryLabelColor : .systemGreen)
            if profile == .laptop {text("↕",in:NSRect(x:right.midX-15,y:54,width:30,height:28),size:22,color:.secondaryLabelColor)}
        }
        setAccessibilityLabel(profile == .external ? "왼쪽 LG Windows, 오른쪽 Dell Mac" : "LG와 Dell Windows, 아래 MacBook")
    }
    private func screen(_ rect:NSRect,name:String,owner:String,color:NSColor) {
        let path = NSBezierPath(roundedRect:rect,xRadius:10,yRadius:10)
        color.withAlphaComponent(0.12).setFill();path.fill()
        color.withAlphaComponent(0.65).setStroke();path.lineWidth = 1;path.stroke()
        text(name,in:NSRect(x:rect.minX+6,y:rect.midY+2,width:rect.width-12,height:20),size:12,color:.labelColor)
        text(owner,in:NSRect(x:rect.minX+6,y:rect.midY-21,width:rect.width-12,height:20),size:12,color:color)
    }
    private func text(_ value:String,in rect:NSRect,size:CGFloat,color:NSColor) {
        let paragraph = NSMutableParagraphStyle();paragraph.alignment = .center
        (value as NSString).draw(in:rect,withAttributes:[.font:NSFont.systemFont(ofSize:size,weight:.medium),.foregroundColor:color,.paragraphStyle:paragraph])
    }
}
