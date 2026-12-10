@testable import ChappDesktop
import Foundation
import Testing

@Suite(.serialized)
struct DiscordTests {
    @Test @MainActor
    func discordAccountCanRequestAndCancelItsQRCode() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)

        let model = InboxModel(bridge: EngineBridge(helperOverride: helper))
        defer { model.quit() }
        model.start()
        try await waitUntil { model.account(.discord)?.challenge == "connect" }
        #expect(model.availableProviders.contains(.discord))

        model.manage(.discord)
        #expect(model.accountSheet == .discord)
        model.authenticate("connect", provider: .discord)
        try await waitUntil { model.account(.discord)?.challenge == "qr" && !model.submittingAccount }
        #expect(model.account(.discord)?.detail == "https://discord.com/ra/test")

        model.authenticate("disconnect", provider: .discord)
        try await waitUntil { model.account(.discord)?.challenge == "connect" && !model.submittingAccount }
        #expect(model.accountError == nil)
    }

    @Test @MainActor
    func discordTogglesTheChosenUnicodeReactionAndResendsAStickerWithoutTheComposer() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.messageFixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
        let model = InboxModel(bridge: EngineBridge(helperOverride: helper))
        defer { model.quit() }
        model.start()
        try await waitUntil { model.chats.count == 1 }
        let chat = try #require(model.chats.first)
        model.select(chat)
        try await waitUntil { model.messages.count == 2 }

        await model.toggleReaction("❤", messageID: "original", in: chat.id)
        #expect(model.reactionError == nil)
        #expect(model.messages.last?.reactions.map(\.emoji) == ["👍"])
        await model.toggleReaction("🎉", messageID: "original", in: chat.id)
        #expect(model.reactionError == nil)
        #expect(model.messages.last?.reactions.map(\.emoji) == ["👍", "🎉"])

        let file = directory.appendingPathComponent("draft.txt")
        try Data("allegato".utf8).write(to: file)
        model.drafts[chat.id] = "Bozza"
        model.attach(file, in: chat.id)
        #expect(model.beginReply("original", in: chat.id))
        let attachment = try #require(model.attachments[chat.id])
        let reply = try #require(model.replies[chat.id])
        #expect(model.canResendSticker("sticker", in: chat.id))
        #expect(!model.canResendSticker("original", in: chat.id))
        model.resendSticker("original", in: chat.id)
        #expect(model.sending.isEmpty)
        model.resendSticker("sticker", in: ChatKey(provider: .discord, rawID: "another-chat"))
        #expect(model.sending.isEmpty)

        model.resendSticker("sticker", in: chat.id)
        model.resendSticker("sticker", in: chat.id)
        try await waitUntil { model.sendError == "Sticker non disponibile" && model.sending.isEmpty }
        #expect(model.drafts[chat.id] == "Bozza")
        #expect(model.attachments[chat.id]?.id == attachment.id)
        #expect(model.replies[chat.id]?.token == reply.token)
        model.resendSticker("sticker", in: chat.id)
        try await waitUntil { model.messages.last?.id == "resent" && model.sending.isEmpty }
        #expect(model.sendError == nil)
        #expect(model.drafts[chat.id] == "Bozza")
        #expect(model.attachments[chat.id]?.id == attachment.id)
        #expect(model.replies[chat.id]?.token == reply.token)
    }

    @MainActor
    private func waitUntil(
        sourceLocation: SourceLocation = #_sourceLocation, _ condition: () -> Bool
    ) async throws {
        let timeout = ContinuousClock.now.advanced(by: .seconds(3))
        while !condition(), ContinuousClock.now < timeout {
            try await Task.sleep(for: .milliseconds(10))
        }
        try #require(condition(), sourceLocation: sourceLocation)
    }

    private static let fixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    challenge=connect
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        detail=null
        [ "$challenge" != qr ] || detail='"https://discord.com/ra/test"'
        printf '{"id":"%s","result":{"mode":"live","accounts":[{"provider":"discord","state":"auth","challenge":"%s","detail":%s}],"chats":[]}}\n' "$id" "$challenge" "$detail"
        ;;
      *'"method":"auth"'*)
        case "$line" in *'"provider":"discord"'*) ;; *) exit 2 ;; esac
        case "$line" in
        *'"text":"connect"'*) [ "$challenge" = connect ] || exit 2; challenge=qr ;;
        *'"text":"disconnect"'*) [ "$challenge" = qr ] || exit 2; challenge=connect ;;
        *) exit 2 ;;
        esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"foreground"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
      *) exit 2 ;;
      esac
    done
    """#

    private static let messageFixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    count=0
    other_reactions=',{"emoji":"❤️","count":1,"mine":true}'
    sticker='{"kind":"sticker","name":"wave.png","mime":"image/png","size":0}'
    response() { printf '{"id":"%s","result":%s}\n' "$id" "$1"; }
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        response '{"mode":"live","accounts":[{"provider":"discord","state":"ready"}],"chats":[{"id":"chat","provider":"discord","title":"Lia","preview":"Sticker","time":10,"unread":0}]}'
        ;;
      *'"method":"messages"'*)
        resent=''
        [ "$count" -lt 2 ] || resent=',{"id":"resent","sender":"Tu","text":"","time":11,"outgoing":true,"media":'"$sticker"'}'
        response '[{"id":"sticker","sender":"Lia","text":"","time":9,"outgoing":false,"media":'"$sticker"'},{"id":"original","sender":"Lia","text":"Ciao","time":10,"outgoing":false,"reactions":[{"emoji":"👍","count":1,"mine":true}'"$other_reactions"']}'"$resent"']'
        ;;
      *'"method":"react"'*)
        for field in '"chatID":"chat"' '"provider":"discord"' '"messageID":"original"'; do
          case "$line" in *"$field"*) ;; *) exit 2 ;; esac
        done
        case "$line" in
        *'"removeReaction":true'*) case "$line" in *'"emoji":"❤️"'*) other_reactions='' ;; *) exit 2 ;; esac ;;
        *'"removeReaction":false'*) case "$line" in *'"emoji":"🎉"'*) other_reactions=',{"emoji":"🎉","count":1,"mine":true}' ;; *) exit 2 ;; esac ;;
        *) exit 2 ;;
        esac
        response '{}'
        ;;
      *'"method":"sendSticker"'*)
        for field in '"chatID":"chat"' '"provider":"discord"' '"messageID":"sticker"'; do
          case "$line" in *"$field"*) ;; *) exit 2 ;; esac
        done
        case "$line" in *'"replyToID":'*|*'"text":'*|*'"uploadID":'*) exit 2 ;; esac
        count=$((count + 1))
        case "$count" in
        1) printf '{"id":"%s","error":"Sticker non disponibile"}\n' "$id" ;;
        2) response '{}' ;;
        *) exit 2 ;;
        esac
        ;;
      *'"method":"foreground"'*) response '{}' ;;
      *) exit 2 ;;
      esac
    done
    """#
}
