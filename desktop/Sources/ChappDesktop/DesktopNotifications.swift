import Foundation
import OSLog
import UserNotifications

struct ForegroundConversation {
    let chat: ChatKey?
    let appIsActive: Bool
    let windowIsVisible: Bool
    let windowIsKey: Bool

    func suppressesNotice(for incomingChat: ChatKey) -> Bool {
        appIsActive && windowIsVisible && windowIsKey && chat == incomingChat
    }
}

struct IncomingMessage: Decodable {
    let provider: Provider
    let chatID, messageID, title, sender, text: String

    var chat: ChatKey { ChatKey(provider: provider, rawID: chatID) }

    var notificationRequest: UNNotificationRequest {
        let content = UNMutableNotificationContent()
        content.title = title.isEmpty || title == chatID ? (sender.isEmpty ? provider.name : sender) : title
        content.subtitle = provider.name
        let prefix = sender.isEmpty || sender == content.title ? "" : "\(sender) · "
        let preview = (prefix + text).split(whereSeparator: \.isWhitespace).joined(separator: " ")
        content.body = preview.count > 180 ? String(preview.prefix(179)) + "…" : preview
        content.sound = .default
        content.userInfo = ["provider": provider.rawValue, "chatID": chatID]
        content.threadIdentifier = "\(provider.rawValue)/\(chatID.utf8.count)/\(chatID)"
        return UNNotificationRequest(identifier: "\(content.threadIdentifier)/\(messageID)", content: content, trigger: nil)
    }

    static func destination(_ info: [AnyHashable: Any]) -> ChatKey? {
        guard let raw = info["provider"] as? String, let provider = Provider(rawValue: raw),
              let chatID = info["chatID"] as? String, !chatID.isEmpty else { return nil }
        return ChatKey(provider: provider, rawID: chatID)
    }
}

@MainActor
final class DesktopNotifications: NSObject, UNUserNotificationCenterDelegate {
    private let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "Chapp", category: "Notifications")
    private var authorization: Task<Void, Never>?
    private var open: ((ChatKey) -> Void)?
    private var shouldSuppress: ((ChatKey) -> Bool)?

    func start(shouldSuppress: @escaping (ChatKey) -> Bool, open: @escaping (ChatKey) -> Void) {
        // Unbundled SwiftPM tools have no macOS notification identity.
        guard Bundle.main.bundleURL.pathExtension == "app",
              ProcessInfo.processInfo.environment["CHAPP_MODE"] != "demo" else { return }
        self.open = open
        self.shouldSuppress = shouldSuppress
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        authorization = Task {
            do {
                _ = try await center.requestAuthorization(options: [.alert, .sound])
            } catch {
                log.error("Richiesta di autorizzazione alle notifiche non riuscita")
            }
        }
    }

    func post(_ message: IncomingMessage) {
        guard let authorization, !suppressesNotice(for: message.chat) else { return }
        Task {
            await authorization.value
            let center = UNUserNotificationCenter.current()
            guard await center.notificationSettings().authorizationStatus != .denied,
                  !suppressesNotice(for: message.chat) else { return }
            do {
                try await center.add(message.notificationRequest)
            } catch {
                log.error("Invio della notifica locale non riuscito")
            }
        }
    }

    private func suppressesNotice(for chat: ChatKey) -> Bool {
        shouldSuppress?(chat) == true
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                            withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        let chat = IncomingMessage.destination(notification.request.content.userInfo)
        Task { @MainActor in
            if let chat, suppressesNotice(for: chat) {
                completionHandler([])
            } else {
                completionHandler([.banner, .list, .sound])
            }
        }
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                            withCompletionHandler completionHandler: @escaping () -> Void) {
        guard response.actionIdentifier == UNNotificationDefaultActionIdentifier,
              let chat = IncomingMessage.destination(response.notification.request.content.userInfo) else {
            completionHandler()
            return
        }
        Task { @MainActor in
            open?(chat)
            completionHandler()
        }
    }
}
