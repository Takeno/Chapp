@testable import ChappDesktop
import Foundation
import Testing
import UserNotifications

struct NotificationTests {
    @Test
    func onlyTheVisibleKeyConversationInAnActiveAppIsSilent() {
        let open = ChatKey(provider: .telegram, rawID: "room")
        let elsewhere = ChatKey(provider: .whatsapp, rawID: "room")
        let state = ForegroundConversation(chat: open, appIsActive: true, windowIsVisible: true, windowIsKey: true)
        #expect(state.suppressesNotice(for: open))
        #expect(!state.suppressesNotice(for: elsewhere))
        #expect(!ForegroundConversation(chat: nil, appIsActive: true, windowIsVisible: true, windowIsKey: true)
            .suppressesNotice(for: open))
        #expect(!ForegroundConversation(chat: open, appIsActive: false, windowIsVisible: true, windowIsKey: true)
            .suppressesNotice(for: open))
        #expect(!ForegroundConversation(chat: open, appIsActive: true, windowIsVisible: false, windowIsKey: true)
            .suppressesNotice(for: open))
        #expect(!ForegroundConversation(chat: open, appIsActive: true, windowIsVisible: true, windowIsKey: false)
            .suppressesNotice(for: open))
    }

    @Test @MainActor
    func dockBadgeCountsAllProvidersThroughTheUnfilteredSnapshot() throws {
        let payload = """
        {"mode":"demo","chats":[
          {"id":"a","provider":"whatsapp","title":"A","preview":"","time":1,"unread":2},
          {"id":"b","provider":"telegram","title":"B","preview":"","time":1,"unread":3},
          {"id":"c","provider":"telegram","title":"C","preview":"","time":1,"unread":0}
        ]}
        """
        let snapshot = try JSONDecoder().decode(Snapshot.self, from: Data(payload.utf8))
        #expect(snapshot.unreadCount == 5)
        #expect(ChappApplicationDelegate.dockBadgeLabel(for: snapshot.unreadCount) == "5")
        #expect(ChappApplicationDelegate.dockBadgeLabel(for: 0) == nil)
    }

    @Test @MainActor
    func unreadChangesArePublishedWithoutAnOpenWindow() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.badgeFixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
        let bridge = EngineBridge(helperOverride: helper)
        let model = InboxModel(bridge: bridge)
        var counts: [Int] = []
        model.onUnreadCountChange = { counts.append($0) }
        model.start()
        try await waitUntil { counts == [5] }

        model.filter(by: .telegram)
        model.unreadOnly = true
        #expect(model.chats.map(\.unread) == [3])
        #expect(!model.isForeground)
        _ = try await bridge.request("fixture-clear", as: EmptyResult.self)
        try await waitUntil { counts == [5, 0] }

        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @MainActor
    private func waitUntil(_ condition: () -> Bool) async throws {
        let timeout = ContinuousClock.now.advanced(by: .seconds(2))
        while !condition() && ContinuousClock.now < timeout {
            try await Task.sleep(for: .milliseconds(5))
        }
        try #require(condition())
    }

    private static let badgeFixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    a=2 b=3
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '{"id":"%s","result":{"mode":"demo","chats":[{"id":"a","provider":"whatsapp","title":"A","preview":"","time":1,"unread":%s},{"id":"b","provider":"telegram","title":"B","preview":"","time":1,"unread":%s}]}}\n' "$id" "$a" "$b"
        ;;
      *'"method":"messages"'*) printf '{"id":"%s","result":[]}\n' "$id" ;;
      *'"method":"foreground"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
      *'"method":"fixture-clear"'*)
        a=0 b=0
        printf '{"event":"changed"}\n{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) exit 2 ;;
      esac
    done
    """#

    @Test
    func requestIsImmediateAndTiedToItsConversation() {
        func message(_ network: Provider, _ id: String) -> IncomingMessage {
            IncomingMessage(provider: network, chatID: "room", messageID: id, title: "Studio",
                            sender: "Lia", text: "Una prova")
        }
        let first = message(.whatsapp, "one").notificationRequest
        let second = message(.whatsapp, "two").notificationRequest
        let other = message(.telegram, "one").notificationRequest
        #expect(first.trigger == nil)
        #expect(first.content.title.contains("Studio"))
        #expect(first.content.body.contains("Lia"))
        #expect(first.content.body.contains("Una prova"))
        #expect(first.identifier == message(.whatsapp, "one").notificationRequest.identifier)
        #expect(first.identifier != second.identifier)
        #expect(first.identifier != other.identifier)
        #expect(first.content.threadIdentifier == second.content.threadIdentifier)
        #expect(first.content.threadIdentifier != other.content.threadIdentifier)
        #expect(IncomingMessage.destination(first.content.userInfo) == ChatKey(provider: .whatsapp, rawID: "room"))
        #expect(IncomingMessage.destination([:]) == nil)
        #expect(IncomingMessage.destination(["provider": "unknown", "chatID": "room"]) == nil)
    }

    @Test
    func directChatUsesOneNameAndBoundedPreview() {
        let event = IncomingMessage(provider: .telegram, chatID: "42", messageID: "7", title: "Nina",
                                    sender: "Nina", text: String(repeating: "🙂", count: 500))
        let content = event.notificationRequest.content
        #expect(!content.body.hasPrefix("Nina"))
        #expect(content.body.count <= 180)
        #expect(content.body.hasSuffix("…"))
        #expect(content.userInfo["text"] == nil)
    }
}
