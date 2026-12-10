@testable import ChappDesktop
import Foundation
import Testing

struct MessageComposerTests {
    @Test @MainActor
    func unsupportedOutgoingMessageCanBeQuotedButCannotBeEdited() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let bridge = try makeBridge(in: directory)
        let model = InboxModel(bridge: bridge)
        model.start()
        try await waitUntil { model.messages.last?.id == "outgoing" }
        #expect(model.availableProviders == [.whatsapp, .telegram])

        let chat = try #require(model.selectedChat)
        let id = "8391046275820416435"
        #expect(!model.beginEdit(id, in: chat.id))
        #expect(model.edits[chat.id] == nil)
        #expect(model.beginReply(id, in: chat.id))
        #expect(model.replies[chat.id]?.quote.id == id)
        #expect(model.replies[chat.id]?.quote.preview == "Unsupported message")

        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @Test
    func unsupportedMetadataPreservesTextAndUsesTheFallbackOnlyWhenNeeded() throws {
        let decoder = JSONDecoder()
        let unsupported = try decoder.decode(Message.self, from: Data(#"""
        {"id":"3A9A929746D402C2F3DE","sender":"Lia","text":"Una didascalia","time":0,"outgoing":false,
         "unsupported":{"kind":"interactiveMessage"}}
        """#.utf8))
        #expect(unsupported.id == "3A9A929746D402C2F3DE")
        #expect(unsupported.unsupported?.kind == "interactiveMessage")
        #expect(unsupported.text == "Una didascalia")
        #expect(unsupported.preview == "Una didascalia")

        let textMessage = try decoder.decode(Message.self, from: Data(#"""
        {"id":"3A9A929746D402C2F3DF","sender":"Tu","text":"Unsupported message","time":0,"outgoing":true}
        """#.utf8))
        #expect(textMessage.unsupported == nil)
        #expect(textMessage.isEditableText)
    }

    @Test @MainActor
    func notificationOpensChatAcrossFiltersAndReturnsToRecentMessages() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let bridge = try makeBridge(in: directory)
        let model = InboxModel(bridge: bridge)
        let key = ChatKey(provider: .telegram, rawID: "chat")
        model.filter(by: .whatsapp)
        model.unreadOnly = true
        model.openNotification(key)
        model.start()
        try await waitUntil { model.messages.last?.id == "outgoing" }
        #expect(model.selection == key)
        #expect(model.providerFilter == nil)
        #expect(!model.unreadOnly)

        await model.openQuotedMessage("incoming", in: key)
        #expect(model.isViewingHistory)
        model.openNotification(key)
        #expect(!model.isViewingHistory)
        #expect(model.threadScrollRequest?.target == .latest)
        model.openNotification(ChatKey(provider: .telegram, rawID: "other"))
        #expect(model.selection?.rawID == "other")
        try await waitUntil { !model.loadingMessages }
        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @Test @MainActor
    func editingPreservesDraftAndSurvivesRejectionAndSelectionChanges() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }

        let bridge = try makeBridge(in: directory)
        let model = InboxModel(bridge: bridge)
        model.start()
        try await waitUntil { model.messages.last?.id == "outgoing" }

        let chat = try #require(model.selectedChat)
        let other = try #require(model.snapshot?.chats.first(where: { $0.rawID == "other" }))
        model.drafts[chat.id] = "bozza\nsu due righe"

        #expect(!model.beginEdit("incoming", in: chat.id))
        #expect(model.beginEdit("outgoing", in: chat.id))
        let first = try #require(model.edits[chat.id])
        #expect(!first.canSave)
        model.updateEdit("Testo da scartare", in: chat.id, token: first.token)
        model.cancelEdit(in: chat.id, token: first.token)
        #expect(model.edits[chat.id] == nil)
        #expect(model.drafts[chat.id] == "bozza\nsu due righe")

        #expect(model.beginEdit("outgoing", in: chat.id))
        let edit = try #require(model.edits[chat.id])
        model.updateEdit("Callback scaduta", in: chat.id, token: first.token)
        #expect(model.edits[chat.id]?.text == "Originale")
        model.updateEdit("Rifiuta", in: chat.id, token: edit.token)
        await model.saveEdit(in: chat.id, token: edit.token)
        #expect(model.edits[chat.id]?.error == "Modifica rifiutata")
        #expect(model.edits[chat.id]?.text == "Rifiuta")
        #expect(model.edits[chat.id]?.saving == false)

        model.updateEdit("Testo corretto", in: chat.id, token: edit.token)
        let save = Task { await model.saveEdit(in: chat.id, token: edit.token) }
        try await waitUntil { model.edits[chat.id]?.saving == true }
        model.select(other, userInitiated: true)
        #expect(model.edits[other.id] == nil)
        try Data().write(to: directory.appendingPathComponent("finish-edit"))
        await save.value
        #expect(model.selection == other.id)
        #expect(model.edits[chat.id] == nil)
        #expect(model.drafts[chat.id] == "bozza\nsu due righe")

        model.select(chat, userInitiated: true)
        try await waitUntil {
            model.messages.last?.edited == true && model.selectedChat?.preview == "Testo corretto"
        }
        #expect(model.messages.last?.text == "Testo corretto")
        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @Test @MainActor
    func cancellingReplyConsumesOneEscapeWithoutDiscardingTheDraft() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let bridge = try makeBridge(in: directory)
        let model = InboxModel(bridge: bridge)
        model.start()
        try await waitUntil { model.messages.last?.id == "outgoing" }

        let chat = try #require(model.selectedChat)
        model.drafts[chat.id] = "Prova risposta"
        #expect(model.beginReply("incoming", in: chat.id))
        let reply = try #require(model.replies[chat.id])

        #expect(model.beginEdit("outgoing", in: chat.id))
        let edit = try #require(model.edits[chat.id])
        #expect(!model.cancelReply(in: chat.id, token: reply.token))
        #expect(model.replies[chat.id]?.token == reply.token)
        model.cancelEdit(in: chat.id, token: edit.token)

        model.send(to: chat.id)
        #expect(!model.cancelReply(in: chat.id, token: reply.token))
        #expect(model.replies[chat.id]?.token == reply.token)
        try await waitUntil { model.sendError == "Risposta rifiutata" }

        #expect(model.cancelReply(in: chat.id, token: reply.token))
        #expect(model.replies[chat.id] == nil)
        #expect(model.selection == chat.id)
        #expect(model.drafts[chat.id] == "Prova risposta")
        #expect(!model.cancelReply(in: chat.id, token: reply.token))

        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @Test @MainActor
    func replyKeepsDraftOnFailureAndSendsWithTheOriginalMessageID() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }

        let bridge = try makeBridge(in: directory)
        let model = InboxModel(bridge: bridge)
        model.start()
        try await waitUntil { model.messages.last?.id == "outgoing" }
        let chat = try #require(model.selectedChat)
        let other = try #require(model.snapshot?.chats.first(where: { $0.rawID == "other" }))

        model.drafts[chat.id] = "Prova risposta"
        #expect(model.beginReply("incoming", in: chat.id))
        let reply = try #require(model.replies[chat.id])
        #expect(reply.quote.sender == "Lia")
        #expect(reply.quote.preview == "Ciao")

        #expect(model.beginEdit("outgoing", in: chat.id))
        let edit = try #require(model.edits[chat.id])
        #expect(!model.beginReply("outgoing", in: chat.id))
        model.cancelEdit(in: chat.id, token: edit.token)
        #expect(model.replies[chat.id]?.token == reply.token)

        model.send(to: chat.id)
        try await waitUntil { model.sendError == "Risposta rifiutata" }
        #expect(model.drafts[chat.id] == "Prova risposta")
        #expect(model.replies[chat.id]?.token == reply.token)

        model.select(other, userInitiated: true)
        #expect(model.replies[other.id] == nil)
        model.select(chat, userInitiated: true)
        model.cancelReply(in: chat.id, token: reply.token)
        #expect(model.replies[chat.id] == nil)
        #expect(model.drafts[chat.id] == "Prova risposta")
        try await waitUntil { model.messages.last?.id == "outgoing" }
        await model.openQuotedMessage("incoming", in: chat.id)
        #expect(model.isViewingHistory)
        #expect(model.beginReply("incoming", in: chat.id))
        model.drafts[chat.id] = "La mia risposta"
        model.send(to: chat.id)
        try await waitUntil {
            model.messages.last?.replyTo?.id == "incoming" && model.selectedChat?.preview == "La mia risposta"
        }
        #expect(model.messages.last?.replyTo?.preview == "Ciao")
        #expect(!model.isViewingHistory)
        #expect(model.drafts[chat.id] == nil)
        #expect(model.replies[chat.id] == nil)

        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @MainActor
    private func makeBridge(in directory: URL) throws -> EngineBridge {
        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
        return EngineBridge(helperOverride: helper)
    }

    @MainActor
    private func waitUntil(sourceLocation: SourceLocation = #_sourceLocation, _ condition: () -> Bool) async throws {
        let timeout = ContinuousClock.now.advanced(by: .seconds(2))
        while !condition() && ContinuousClock.now < timeout {
            try await Task.sleep(for: .milliseconds(5))
        }
        try #require(condition(), sourceLocation: sourceLocation)
    }

    private static let fixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    fixture_dir=$(dirname "$0")
    text=Originale
    edited=false
    revision=1
    reply=""
    preview=Originale
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '{"id":"%s","result":{"mode":"demo","accounts":[],"chats":[{"id":"chat","provider":"telegram","title":"Lia","preview":"%s","time":1800000001,"unread":0,"messageRevision":%s},{"id":"other","provider":"telegram","title":"Ada","preview":"","time":0,"unread":0}]}}\n' "$id" "$preview" "$revision"
        ;;
      *'"method":"messages"'*)
        case "$line" in
        *'"chatID":"chat"'*)
          printf '{"id":"%s","result":[{"id":"incoming","text":"Ciao","sender":"Lia","time":1800000000,"outgoing":false},{"id":"8391046275820416435","text":"","sender":"Tu","time":1800000000,"outgoing":true,"unsupported":{"kind":"messageMediaPoll"}},{"id":"outgoing","text":"%s","sender":"Tu","time":1800000001,"outgoing":true,"edited":%s}%s]}\n' "$id" "$text" "$edited" "$reply"
          ;;
        *'"chatID":"other"'*) printf '{"id":"%s","result":[]}\n' "$id" ;;
        *) exit 2 ;;
        esac
        ;;
      *'"method":"edit"'*)
        case "$line" in *'"chatID":"chat"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"provider":"telegram"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"messageID":"outgoing"'*) ;; *) exit 2 ;; esac
        case "$line" in
        *'"text":"Rifiuta"'*) printf '{"id":"%s","error":"Modifica rifiutata"}\n' "$id" ;;
        *'"text":"Testo corretto"'*)
          # Keep the save in flight until the test switches conversations.
          attempts=0
          while [ ! -f "$fixture_dir/finish-edit" ]; do
            [ -d "$fixture_dir" ] && [ "$attempts" -lt 200 ] || exit 3
            attempts=$((attempts + 1))
            sleep 0.02
          done
          text="Testo corretto"
          preview="$text"
          edited=true
          revision=2
          printf '{"id":"%s","result":{}}\n' "$id"
          ;;
        *) exit 2 ;;
        esac
        ;;
      *'"method":"send"'*)
        case "$line" in *'"chatID":"chat"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"provider":"telegram"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"replyToID":"incoming"'*) ;; *) exit 2 ;; esac
        case "$line" in
        *'"text":"Prova risposta"'*) printf '{"id":"%s","error":"Risposta rifiutata"}\n' "$id" ;;
        *'"text":"La mia risposta"'*)
          preview="La mia risposta"
          revision=2
          reply=',{"id":"reply","text":"La mia risposta","sender":"Tu","time":1800000002,"outgoing":true,"replyTo":{"id":"incoming","sender":"Lia","text":"Ciao"}}'
          printf '{"id":"%s","result":{}}\n' "$id"
          ;;
        *) exit 2 ;;
        esac
        ;;
      *'"method":"foreground"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) exit 2 ;;
      esac
    done
    """#
}
