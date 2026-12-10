@testable import ChappDesktop
import Foundation
import Testing

struct QuoteNavigationTests {
    @Test @MainActor
    func keepsHistoryAcrossRefreshAndDiscardsLookupsFromAnotherConversation() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)

        let bridge = EngineBridge(helperOverride: helper)
        let model = InboxModel(bridge: bridge)
        model.start()
        try await waitUntil { model.messages.last?.id == "recent-1" && !model.loadingMessages }
        let chat = try #require(model.selectedChat)
        let other = try #require(model.snapshot?.chats.first(where: { $0.rawID == "other" }))
        model.select(chat, userInitiated: true)
        model.setForeground(true)

        await model.openQuotedMessage("already-loaded", in: chat.id)
        #expect(model.threadScrollRequest?.target == .message("already-loaded"))
        #expect(model.isViewingHistory)
        #expect(model.messages.last?.receiptLabel == "Letto")
        let first = model.threadScrollRequest
        await model.openQuotedMessage("already-loaded", in: chat.id)
        #expect(model.threadScrollRequest != first)
        #expect(await model.markVisibleChatRead(chat.id, throughID: "recent-1") == nil)

        _ = try await bridge.request("fixture-update", as: EmptyResult.self)
        model.requestRefresh()
        try await waitUntil { model.selectedChat?.messageRevision == 2 && !model.loadingMessages }
        #expect(model.messages.last?.id == "recent-1")
        #expect(model.messages.last?.receiptLabel == nil)
        #expect(await model.markVisibleChatRead(chat.id, throughID: "recent-1") == nil)

        await model.openQuotedMessage("earlier", in: chat.id)
        #expect(model.messages.map(\.id) == ["earlier", "next"])
        #expect(model.threadScrollRequest?.target == .message("earlier"))
        #expect(model.messages.first?.receiptLabel == "Letto")
        _ = try await bridge.request("fixture-receipt", as: EmptyResult.self)
        model.requestRefresh()
        try await waitUntil { model.messages.last?.receiptLabel == "Letto" }
        #expect(model.messages.map(\.id) == ["earlier", "next"])
        #expect(model.messages.first?.receiptLabel == nil)
        #expect(model.threadScrollRequest?.target == .message("earlier"))
        await model.openQuotedMessage("oldest", in: chat.id)
        #expect(model.messages.map(\.id) == ["oldest"])
        #expect(model.threadScrollRequest?.target == .message("oldest"))
        #expect(await model.markVisibleChatRead(chat.id, throughID: "oldest") == nil)

        await model.openQuotedMessage("missing", in: chat.id)
        #expect(model.quoteNavigationNotice == "Messaggio originale non disponibile.")
        #expect(model.messages.map(\.id) == ["oldest"])

        let oldPage = model.recentPageID
        model.showLatest(in: chat.id)
        #expect(model.recentPageID != oldPage)
        #expect(!model.isViewingHistory)
        #expect(model.threadScrollRequest?.target == .latest)
        #expect(model.quoteNavigationNotice == nil)
        try await waitUntil { model.messages.last?.id == "recent-3" && !model.loadingMessages }
        #expect(model.messages.last?.receiptLabel == "Inviato")

        let slowLookup = Task { await model.openQuotedMessage("slow", in: chat.id) }
        try await waitUntil { model.loadingQuotedMessage }
        model.select(other, userInitiated: true)
        await slowLookup.value
        try await waitUntil { model.messages.last?.id == "other-message" && !model.loadingMessages }
        #expect(!model.isViewingHistory)
        #expect(!model.loadingQuotedMessage)
        #expect(model.threadScrollRequest == nil)
        #expect(model.quoteNavigationNotice == nil)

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

    private static let fixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    revision=1
    reply() { printf '{"id":"%s","result":%s}\n' "$id" "$1"; }
    message() { printf '{"id":"%s","sender":"Lia","text":"Una prova","time":10,"outgoing":false}' "$1"; }
    outgoing() {
      printf '{"id":"%s","sender":"Tu","text":"Una prova","time":10,"outgoing":true,"lastSent":%s,"lastReadAt":%s}' "$1" "$2" "$3"
    }
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '{"id":"%s","result":{"mode":"demo","accounts":[],"chats":[{"id":"chat","provider":"telegram","title":"Lia","preview":"Uno","time":10,"unread":1,"messageRevision":%s},{"id":"other","provider":"telegram","title":"Ada","preview":"Due","time":1,"unread":0}]}}\n' "$id" "$revision"
        ;;
      *'"method":"messages"'*)
        case "$line" in
        *'"chatID":"other"'*) reply "[$(message other-message)]" ;;
        *'"messageID":"already-loaded"'*) reply "[$(message already-loaded),$(outgoing recent-1 null null)]" ;;
        *'"messageID":"earlier"'*)
          if [ "$revision" -lt 3 ]; then
            reply "[$(outgoing earlier null -1),$(outgoing next null null)]"
          else
            reply "[$(outgoing earlier null null),$(outgoing next null -1)]"
          fi
          ;;
        *'"messageID":"oldest"'*) reply "[$(message oldest)]" ;;
        *'"messageID":"slow"'*) sleep 0.10; reply "[$(message slow)]" ;;
        *'"messageID":"missing"'*) printf '{"id":"%s","error":"missing"}\n' "$id" ;;
        *'"messageID":'*) exit 2 ;;
        *)
          read_at=-1
          if [ "$revision" -ge 3 ]; then read_at=null; fi
          reply "[$(message already-loaded),$(outgoing "recent-$revision" true "$read_at")]"
          ;;
        esac
        ;;
      *'"method":"fixture-update"'*) revision=2; reply '{}' ;;
      *'"method":"fixture-receipt"'*) revision=3; reply '{}' ;;
      *'"method":"foreground"'*) reply '{}' ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) exit 2 ;;
      esac
    done
    """#
}
