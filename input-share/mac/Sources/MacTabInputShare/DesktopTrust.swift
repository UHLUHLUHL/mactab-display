import AppKit
import Security

enum DesktopTrust {
    private static let service = "com.androidmac.mactab.desktop-inputshare.connection"
    private static let keychain = DispatchQueue(label:"mactab.desktop.keychain",qos:.utility)
    static func authorize(peer: NetworkPeer, fingerprint: String, isCurrent: @escaping () -> Bool, completion: @escaping (String?) -> Void) {
        let prefs = UserDefaults(suiteName:DesktopBuild.settingsDomain)!
        let trustKey = "trustedCertificate:\(peer.id)"
        if prefs.string(forKey:trustKey) != fingerprint {
            let alert = NSAlert();alert.messageText = "\(peer.name) 연결 확인"
            alert.informativeText = "Windows에 표시된 기기 코드가 아래와 같은지 확인하세요.\n\n\(fingerprint.prefix(16))\n\n처음 연결하는 기기를 확인하는 과정입니다."
            alert.addButton(withTitle:"일치함");alert.addButton(withTitle:"취소")
            guard alert.runModal() == .alertFirstButtonReturn,isCurrent() else {completion(nil);return}
            prefs.set(fingerprint,forKey:trustKey)
        }
        // All accesses to finished happen on main. A slow or locked Keychain
        // must neither freeze the window nor force an authorization dialog.
        var finished = false
        let finish: (String?) -> Void = { saved in
            guard !finished else{return};finished = true
            guard isCurrent() else{return}
            if let saved,!saved.isEmpty {completion(saved);return}
            let alert = NSAlert();alert.messageText = "Windows 연결 키"
            alert.informativeText = "Windows의 검은 실행 창 맨 위에서 ‘Connection key …:’ 뒤 문자열 전체를 복사해 넣으세요.\n\n⌘V 또는 ‘붙여넣기’ 버튼을 사용하세요. 공백과 줄바꿈은 자동으로 제거됩니다. ‘Device code’는 기기 확인용입니다."
            let entry = ConnectionKeyEntry()
            alert.accessoryView = entry;alert.addButton(withTitle:"연결");alert.addButton(withTitle:"취소")
            alert.window.initialFirstResponder = entry.field
            guard alert.runModal() == .alertFirstButtonReturn,isCurrent() else{completion(nil);return}
            let token = entry.field.stringValue.filter { !$0.isWhitespace }
            completion(token.isEmpty ? nil : token)
        }
        keychain.async {
            let saved: String? = withoutInteraction {
                var query = base(fingerprint)
                query[kSecReturnData as String] = true;query[kSecMatchLimit as String] = kSecMatchLimitOne
                query[kSecUseAuthenticationUI as String] = kSecUseAuthenticationUIFail
                var result: CFTypeRef?
                guard SecItemCopyMatching(query as CFDictionary,&result) == errSecSuccess,let data = result as? Data else{return nil}
                return String(data:data,encoding:.utf8)
            }
            DispatchQueue.main.async {finish(saved)}
        }
        DispatchQueue.main.asyncAfter(deadline:.now()+1) {finish(nil)}
    }
    static func rememberValidated(_ token:String,fingerprint:String) {
        guard !token.isEmpty else{return}
        keychain.async {
            withoutInteraction {
                let query = base(fingerprint),value = [kSecValueData as String:Data(token.utf8)]
                if SecItemUpdate(query as CFDictionary,value as CFDictionary) == errSecItemNotFound {
                    var item = query;item[kSecValueData as String] = Data(token.utf8)
                    item[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
                    _ = SecItemAdd(item as CFDictionary,nil)
                }
            }
        }
    }
    static func forgetKey(_ fingerprint:String) {keychain.async {withoutInteraction {_ = SecItemDelete(base(fingerprint) as CFDictionary)}}}
    private static func base(_ fingerprint:String) -> [String:Any] {
        [kSecClass as String:kSecClassGenericPassword,kSecAttrService as String:service,kSecAttrAccount as String:fingerprint]
    }
    private static func withoutInteraction<T>(_ body:() -> T) -> T {
        var previous = DarwinBoolean(false)
        _ = SecKeychainGetUserInteractionAllowed(&previous)
        _ = SecKeychainSetUserInteractionAllowed(false)
        defer {_ = SecKeychainSetUserInteractionAllowed(previous.boolValue)}
        return body()
    }
}

/// Explicit paste also works when the menu-bar utility has no visible Edit menu.
private final class ConnectionKeyEntry: NSView {
    let field = NSSecureTextField(frame:NSRect(x:0,y:34,width:420,height:24))
    override init(frame:NSRect) {
        super.init(frame:frame)
        field.placeholderString = "연결 키";field.setAccessibilityLabel("Windows 연결 키")
        addSubview(field)
        let paste = NSButton(title:"붙여넣기",target:self,action:#selector(pasteKey))
        paste.frame = NSRect(x:0,y:0,width:100,height:28);paste.bezelStyle = .rounded
        addSubview(paste)
    }
    convenience init() {self.init(frame:NSRect(x:0,y:0,width:420,height:62))}
    required init?(coder:NSCoder) {fatalError()}
    @objc private func pasteKey() {
        guard let text = NSPasteboard.general.string(forType:.string) else{return}
        field.stringValue = text.filter { !$0.isWhitespace }
        window?.makeFirstResponder(field)
    }
}
