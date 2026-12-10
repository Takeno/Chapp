@testable import ChappDesktop
import Foundation
import Testing

struct ChatPreferencesTests {
    @Test @MainActor
    func pinnedChatsKeepSnapshotOrderAndSelectionAcrossFilters() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)

        let bridge = EngineBridge(helperOverride: helper)
        let model = InboxModel(bridge: bridge)
        defer { model.quit() }
        model.start()
        try await waitUntil { model.snapshot != nil }

        let telegramPin = ChatKey(provider: .telegram, rawID: "shared")
        let whatsappPin = ChatKey(provider: .whatsapp, rawID: "shared")
        let ordinary = ChatKey(provider: .whatsapp, rawID: "ordinary")
        #expect(model.pinnedChats.map(\.id) == [telegramPin, whatsappPin])
        #expect(model.chats.map(\.id) == [ordinary])
        #expect(model.snapshot?.unreadCount == 3)

        let selected = try #require(model.pinnedChats.first)
        model.select(selected, userInitiated: true)
        try await waitUntil { !model.loadingMessages }
        model.filter(by: .whatsapp)
        model.unreadOnly = true
        #expect(model.pinnedChats.map(\.id) == [telegramPin, whatsappPin])
        #expect(model.chats.isEmpty)
        #expect(model.selection == telegramPin)
        #expect(model.hasOpenedSelection)

        await model.updateChatPreference(.pinned(false), in: whatsappPin)
        try await waitUntil { !model.updatingChatPreferences.contains(whatsappPin) }
        #expect(model.pinnedChats.map(\.id) == [telegramPin])
        #expect(model.chats.map(\.id) == [whatsappPin])
        #expect(model.selection == telegramPin)

        _ = try await bridge.request("check-message-requests", as: EmptyResult.self)
        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @MainActor
    private func waitUntil(_ condition: () -> Bool) async throws {
        let deadline = ContinuousClock.now.advanced(by: .seconds(3))
        while !condition(), ContinuousClock.now < deadline {
            try await Task.sleep(for: .milliseconds(10))
        }
        try #require(condition())
    }

    private static let fixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    pinned=true
    message_requests=0
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '{"id":"%s","result":{"mode":"live","accounts":[],"chats":[' "$id"
        printf '{"id":"ordinary","provider":"whatsapp","title":"Altra","preview":"","time":3,"unread":0},'
        printf '{"id":"shared","provider":"telegram","title":"Telegram","preview":"","time":2,"unread":0,"pinned":true},'
        printf '{"id":"shared","provider":"whatsapp","title":"WhatsApp","preview":"","time":1,"unread":3,"pinned":%s}]}}\n' "$pinned"
        ;;
      *'"method":"messages"'*)
        message_requests=$((message_requests + 1))
        printf '{"id":"%s","result":[]}\n' "$id"
        ;;
      *'"method":"setPinned"'*)
        case "$line" in *'"chatID":"shared"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"provider":"whatsapp"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"active":false'*) ;; *) exit 2 ;; esac
        pinned=false
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"check-message-requests"'*)
        [ "$message_requests" = 1 ] || exit 2
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"foreground"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) printf '{"id":"%s","error":"Unexpected method"}\n' "$id" ;;
      esac
    done
    """#
}
