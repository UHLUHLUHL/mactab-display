import AppKit

enum DesktopPreview {
    private static var retainedWindow: ShareWindow?
    static func show() {
        let app = NSApplication.shared
        app.setActivationPolicy(.regular)
        retainedWindow = ShareWindow(controller:ShareController(preview:true))
        retainedWindow?.showWindow(nil)
        app.activate(ignoringOtherApps:true)
        app.run()
    }
    static func render(to url: URL) {
        _ = NSApplication.shared
        NSApp.setActivationPolicy(.prohibited)
        let controller = ShareController(preview:true,desktopConfiguredPreview:!CommandLine.arguments.contains("--preview-unconfigured"))
        let window = ShareWindow(controller: controller)
        guard let content = window.window?.contentView else { fatalError("No content view") }
        content.layoutSubtreeIfNeeded()
        guard let bitmap = content.bitmapImageRepForCachingDisplay(in: content.bounds) else { fatalError("No bitmap") }
        content.cacheDisplay(in: content.bounds,to:bitmap)
        guard let png = bitmap.representation(using:.png,properties:[:]) else {fatalError("No PNG")}
        do { try png.write(to:url);print("Rendered desktop controls: \(url.path)") }
        catch {fatalError(error.localizedDescription)}
    }
}
