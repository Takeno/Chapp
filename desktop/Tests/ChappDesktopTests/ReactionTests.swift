@testable import ChappDesktop
import Foundation
import Testing

struct ReactionTests {
    @Test
    func decodesReactionSummariesAndDefaultsMissingFields() throws {
        let decoder = JSONDecoder()
        let withReactions = try decoder.decode(Message.self, from: Data(#"""
        {"id":"message","sender":"Lia","text":"Ciao","time":0,"outgoing":false,
         "reactions":[{"emoji":"👍","count":2,"mine":true},{"emoji":"🎉","count":1}]}
        """#.utf8))
        #expect(withReactions.reactions.map(\.id) == ["👍", "🎉"])
        #expect(withReactions.reactions.map(\.count) == [2, 1])
        #expect(withReactions.reactions.map(\.mine) == [true, false])

        let withoutReactions = try decoder.decode(Message.self, from: Data(#"""
        {"id":"message","sender":"Lia","text":"Ciao","time":0,"outgoing":false}
        """#.utf8))
        #expect(withoutReactions.reactions.isEmpty)
    }

    @Test @MainActor
    func reactsToHistoricalMessageWithoutAnEventAndKeepsTheComposer() async throws {
        let fixture = try Fixture()
        let model = InboxModel(bridge: fixture.bridge)
        model.start()
        try await waitUntil { model.messages.first?.id == "recent" }
        let chat = try #require(model.selectedChat)
        model.drafts[chat.id] = "Bozza"
        #expect(model.beginReply("recent", in: chat.id))
        #expect(model.beginEdit("recent", in: chat.id))
        let edit = try #require(model.edits[chat.id])
        model.updateEdit("Modifica", in: chat.id, token: edit.token)
        let reply = model.replies[chat.id]?.token

        await model.openQuotedMessage("earlier", in: chat.id)
        let scroll = model.threadScrollRequest
        #expect(model.messages.map(\.id) == ["earlier", "next"])
        #expect(model.messages.first?.reactions.map(\.mine) == [false])

        let add = Task { await model.toggleReaction("👍", messageID: "earlier", in: chat.id) }
        try await waitUntil { model.isReacting(to: "earlier", in: chat.id) }
        await model.toggleReaction("❤️", messageID: "earlier", in: chat.id)
        try fixture.releaseReaction()
        await add.value
        #expect(!model.isReacting(to: "earlier", in: chat.id))
        #expect(model.messages.first?.reactions.map(\.id) == ["🎉", "👍"])
        #expect(model.messages.first?.reactions.last?.mine == true)

        await model.toggleReaction("😡", messageID: "earlier", in: chat.id)
        #expect(model.reactionError == "Reazione rifiutata")
        #expect(model.messages.first?.reactions.last?.id == "👍")
        model.reactionError = nil

        await model.toggleReaction("❤️", messageID: "earlier", in: chat.id)
        #expect(model.messages.first?.reactions.last?.id == "❤️")
        #expect(model.messages.first?.reactions.last?.mine == true)
        await model.toggleReaction("❤", messageID: "earlier", in: chat.id)
        #expect(model.messages.first?.reactions.map(\.id) == ["🎉"])
        #expect(model.messages.map(\.id) == ["earlier", "next"])
        #expect(model.threadScrollRequest == scroll)
        #expect(model.reactionError == nil)
        #expect(model.drafts[chat.id] == "Bozza")
        #expect(model.replies[chat.id]?.token == reply)
        #expect(model.edits[chat.id]?.text == "Modifica")
        try await fixture.stop()
    }

    @Test @MainActor
    func doesNotSendStaleActionsOrShowTheirErrorsInAnotherChat() async throws {
        let fixture = try Fixture()
        let model = InboxModel(bridge: fixture.bridge)
        model.start()
        try await waitUntil { model.messages.first?.id == "recent" }
        let chat = try #require(model.selectedChat)
        let other = try #require(model.snapshot?.chats.first(where: { $0.rawID == "other" }))

        let rejected = Task { await model.toggleReaction("😢", messageID: "recent", in: chat.id) }
        try await waitUntil { model.isReacting(to: "recent", in: chat.id) }
        model.select(other, userInitiated: true)
        #expect(!model.isReacting(to: "recent", in: other.id))
        await model.toggleReaction("🎉", messageID: "recent", in: chat.id)
        try fixture.releaseReaction()
        await rejected.value
        try await waitUntil { model.messages.first?.id == "recent" && !model.loadingMessages }
        #expect(model.messages.first?.sender == "Ada")
        #expect(model.messages.first?.reactions.isEmpty == true)
        #expect(model.reactionError == nil)
        try await fixture.stop()
    }

    @MainActor
    private func waitUntil(sourceLocation: SourceLocation = #_sourceLocation, _ condition: () -> Bool) async throws {
        let timeout = ContinuousClock.now.advanced(by: .seconds(2))
        while !condition() && ContinuousClock.now < timeout {
            try await Task.sleep(for: .milliseconds(5))
        }
        try #require(condition(), sourceLocation: sourceLocation)
    }

    @MainActor
    private final class Fixture {
        let directory: URL
        let bridge: EngineBridge

        init() throws {
            directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
            let helper = directory.appendingPathComponent("chapp")
            try Self.script.write(to: helper, atomically: true, encoding: .utf8)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
            bridge = EngineBridge(helperOverride: helper)
        }

        deinit {
            try? FileManager.default.removeItem(at: directory)
        }

        func releaseReaction() throws {
            try Data().write(to: directory.appendingPathComponent("finish-reaction"))
        }

        func stop() async throws {
            bridge.onDisconnect = nil
            let _: EmptyResult = try await bridge.request("fixture-status", as: EmptyResult.self)
            _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
        }

        private static let script = #"""
        #!/bin/sh
        [ "$1" = ipc ] || exit 1
        fixture_dir=$(dirname "$0")
        mine=''
        wait_for_release() {
          attempts=0
          while [ ! -f "$fixture_dir/finish-reaction" ]; do
            [ -d "$fixture_dir" ] && [ "$attempts" -lt 100 ] || exit 3
            attempts=$((attempts + 1))
            sleep 0.02
          done
        }
        reply() { printf '{"id":"%s","result":%s}\n' "$id" "$1"; }
        reject() { printf '{"id":"%s","error":"Reazione rifiutata"}\n' "$id"; }
        while IFS= read -r line; do
          id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
          case "$line" in
          *'"method":"snapshot"'*)
            reply '{"mode":"demo","accounts":[],"chats":[{"id":"chat","provider":"telegram","title":"Lia","preview":"Ciao","time":10,"unread":0},{"id":"other","provider":"telegram","title":"Ada","preview":"Due","time":0,"unread":0}]}'
            ;;
          *'"method":"messages"'*)
            case "$line" in
            *'"chatID":"other"'*) reply '[{"id":"recent","sender":"Ada","text":"Due","time":0,"outgoing":false}]' ;;
            *'"messageID":"earlier"'*)
              reply "[{\"id\":\"earlier\",\"sender\":\"Lia\",\"text\":\"Uno\",\"time\":1,\"outgoing\":false,\"reactions\":[{\"emoji\":\"🎉\",\"count\":2}$mine]},{\"id\":\"next\",\"sender\":\"Lia\",\"text\":\"Due\",\"time\":2,\"outgoing\":false}]"
              ;;
            *'"chatID":"chat"'*) reply '[{"id":"recent","sender":"Tu","text":"Ciao","time":10,"outgoing":true}]' ;;
            *) exit 2 ;;
            esac
            ;;
          *'"method":"react"'*)
            case "$line" in *'"chatID":"chat"'*) ;; *) exit 2 ;; esac
            case "$line" in *'"provider":"telegram"'*) ;; *) exit 2 ;; esac
            case "$line" in
            *'"messageID":"recent"'*)
              case "$line" in *'"emoji":"😢"'*) wait_for_release; reject ;; *) exit 2 ;; esac
              ;;
            *'"messageID":"earlier"'*)
              case "$line" in
              *'"emoji":"👍"'*) wait_for_release; mine=',{"emoji":"👍","count":1,"mine":true}'; reply '{}' ;;
              *'"emoji":"❤️"'*) mine=',{"emoji":"❤️","count":1,"mine":true}'; reply '{}' ;;
              *'"emoji":""'*) mine=''; reply '{}' ;;
              *'"emoji":"😡"'*) reject ;;
              *) exit 2 ;;
              esac
              ;;
            *) exit 2 ;;
            esac
            ;;
          *'"method":"foreground"'*|*'"method":"fixture-status"'*) reply '{}' ;;
          *'"method":"quit-fixture"'*) exit 0 ;;
          *) exit 2 ;;
          esac
        done
        """#
    }
}
