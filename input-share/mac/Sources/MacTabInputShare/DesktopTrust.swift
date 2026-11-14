import AppKit
import Security

enum DesktopTrust {
    private static let service = "com.androidmac.mactab.desktop-inputshare.connection"
    static func authorize(peer: NetworkPeer, fingerprint: String) -> String? {
        let prefs = UserDefaults(suiteName: DesktopBuild.settingsDomain)!
        let key = "trustedCertificate:\(peer.id)"
        if prefs.string(forKey: key) != fingerprint {
            let alert = NSAlert()
            alert.messageText = "\(peer.name) 연결 확인"
            alert.informativeText = "Windows에 표시된 기기 코드가 아래와 같은지 확인하세요.\n\n\(fingerprint.prefix(16))\n\n처음 연결하는 기기를 확인하는 과정입니다."
            alert.addButton(withTitle: "일치함"); alert.addButton(withTitle: "취소")
            guard alert.runModal() == .alertFirstButtonReturn else { return nil }
            prefs.set(fingerprint, forKey: key)
        }
        if let saved = read(fingerprint), !saved.isEmpty { return saved }
        let alert = NSAlert()
        alert.messageText = "Windows 연결 키"
        alert.informativeText = "Windows Input Share 창에 표시된 연결 키를 입력하세요."
        let field = NSSecureTextField(frame: NSRect(x: 0, y: 0, width: 420, height: 24))
        field.placeholderString = "연결 키"
        alert.accessoryView = field
        alert.addButton(withTitle: "연결"); alert.addButton(withTitle: "취소")
        guard alert.runModal() == .alertFirstButtonReturn else { return nil }
        let token = field.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !token.isEmpty else { return nil }
        let query: [String: Any] = [kSecClass as String: kSecClassGenericPassword,
                                   kSecAttrService as String: service, kSecAttrAccount as String: fingerprint]
        SecItemDelete(query as CFDictionary)
        var item = query
        item[kSecValueData as String] = Data(token.utf8)
        item[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        _ = SecItemAdd(item as CFDictionary, nil)
        return token
    }
    static func forgetKey(_ fingerprint: String) {
        SecItemDelete([kSecClass as String: kSecClassGenericPassword,
                       kSecAttrService as String: service, kSecAttrAccount as String: fingerprint] as CFDictionary)
    }
    private static func read(_ fingerprint: String) -> String? {
        let query: [String: Any] = [kSecClass as String: kSecClassGenericPassword,
                                   kSecAttrService as String: service, kSecAttrAccount as String: fingerprint,
                                   kSecReturnData as String: true, kSecMatchLimit as String: kSecMatchLimitOne]
        var result: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &result) == errSecSuccess,
              let data = result as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }
}
