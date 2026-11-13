import Foundation

/// Opt-in bounded-rate diagnostics. Never records key codes, text, or clipboard contents.
enum HandoffTrace {
    private static let queue = DispatchQueue(label:"mactab.inputshare.trace")
    private static var output: FileHandle?
    static var enabled: Bool { output != nil }
    static func configure() {
        let args = CommandLine.arguments
        guard let i = args.firstIndex(of:"--trace"), args.indices.contains(i+1) else { return }
        let path = args[i+1]
        FileManager.default.createFile(atPath:path,contents:nil)
        output = FileHandle(forWritingAtPath:path)
    }
    static func write(_ text: @autoclosure () -> String) {
        guard let output else { return }
        let line = String(format:"%.4f ",ProcessInfo.processInfo.systemUptime)+text()+"\n"
        queue.async { try? output.write(contentsOf:Data(line.utf8)) }
    }
}
