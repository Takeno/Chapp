@testable import ChappDesktop
import AppKit
import Foundation
import Testing

struct MediaTests {
    @Test
    func mediaOnlyMessagesHaveAnAccessiblePreviewAndSizePolicy() throws {
        let json = #"{"id":"a","text":"","sender":"Ada","time":1,"outgoing":false,"media":{"kind":"image","name":"foto.jpg","mime":"image/jpeg","size":1024}}"#
        let message = try JSONDecoder().decode(Message.self, from: Data(json.utf8))
        #expect(message.preview == "Foto")
        #expect(message.media?.canAutoPreview == true)
        let large = MessageMedia(kind: .image, name: "big.jpg", mime: "image/jpeg", size: 9 << 20)
        #expect(!large.canAutoPreview)
        let gif = MessageMedia(kind: .image, name: "hello.gif", mime: "image/gif", size: 1024)
        #expect(gif.label == "GIF")
        #expect(gif.canAutoPreview)
        #expect(!MessageMedia(kind: .video, name: "video.mp4", mime: "video/mp4", size: 1024).canAutoPreview)
    }

    @Test
    func validatesLocalAttachmentAndStageSize() throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let url = directory.appendingPathComponent("test.txt")
        let copy = directory.appendingPathComponent("stage")
        try Data().write(to: copy)
        #expect(throws: MediaError.self) { try MediaDraft(url: directory) }
        #expect(throws: MediaError.self) { try MediaDraft(url: copy) }
        try Data("Ciao".utf8).write(to: url)
        let draft = try MediaDraft(url: url)
        try draft.stage(at: copy)
        #expect(try Data(contentsOf: copy) == Data("Ciao".utf8))
        try Data("File sostituito".utf8).write(to: url)
        #expect(throws: MediaError.self) { try draft.stage(at: copy) }
        let file = try FileHandle(forWritingTo: url)
        try file.truncate(atOffset: UInt64(MessageMedia.maxBytes + 1))
        try file.close()
        #expect(throws: MediaError.self) { try MediaDraft(url: url) }
    }

    @Test(.serialized, arguments: ["whatsapp", "discord"], [false, true]) @MainActor
    func failedMediaSendKeepsDraftAndSuccessfulRetryConsumesIt(provider: String, pastedImage: Bool) async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: dir) }
        let helper = dir.appendingPathComponent("chapp")
        try Self.fixture.replacingOccurrences(of: "__provider__", with: provider)
            .write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
        let file = dir.appendingPathComponent("test.txt")
        try Data("prova".utf8).write(to: file)
        let bridge = EngineBridge(helperOverride: helper)
        let model = InboxModel(bridge: bridge)
        model.start()
        try await wait { model.chats.count == 2 }
        let chat = try #require(model.chats.first)
        model.select(chat)
        try await wait { model.messages.count == 1 }
        let other = try #require(model.chats.last)
        #expect(!model.beginEdit("original", in: chat.id))
        #expect(model.beginReply("original", in: chat.id))
        #expect(model.replies[chat.id]?.quote.preview == "test.txt")
        model.drafts[chat.id] = "Riprova"
        if pastedImage {
            let item = NSPasteboardItem()
            let image = try ComposerImagePasteTests.imageData(as: .png)
            #expect(item.setData(image, forType: .png))
            #expect(model.attachPastedImage(from: [item], in: chat.id))
        } else {
            model.attach(file, in: chat.id)
        }
        let attachment = try #require(model.attachments[chat.id])
        #expect(attachment.url == (pastedImage ? nil : file))
        #expect(model.drafts[chat.id] == "Riprova")
        #expect(model.replies[chat.id]?.quote.id == "original")
        #expect(model.sending.isEmpty)

        model.send(to: chat.id)
        try await wait { model.sendError == "Errore demo" }
        #expect(model.attachments[chat.id]?.id == attachment.id)
        #expect(model.drafts[chat.id] == "Riprova")
        model.select(other)
        #expect(model.attachments[other.id] == nil)
        model.select(chat)
        model.drafts[chat.id] = ""
        model.send(to: chat.id)
        try await wait { model.sending.isEmpty }
        #expect(model.sendError == nil)
        #expect(model.attachments[chat.id] == nil)
        #expect(model.replies[chat.id] == nil)
        #expect(!FileManager.default.fileExists(atPath: dir.appendingPathComponent("upload").path))
        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @MainActor private func wait(_ done: () -> Bool) async throws {
        let deadline = ContinuousClock.now.advanced(by: .seconds(4))
        while !done(), ContinuousClock.now < deadline { try await Task.sleep(for: .milliseconds(10)) }
        try #require(done())
    }

    private static let fixture = #"""
    #!/bin/sh
    stage="$(dirname "$0")/upload"
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '{"id":"%s","result":{"mode":"live","chats":[{"id":"a","provider":"__provider__","title":"Ada","preview":"test.txt","time":1,"unread":0},{"id":"b","provider":"telegram","title":"B","preview":"","time":1,"unread":0}]}}\n' "$id" ;;
      *'"method":"messages"'*)
        printf '{"id":"%s","result":[{"id":"original","sender":"Tu","text":"","time":1,"outgoing":true,"media":{"name":"test.txt","mime":"text/plain","size":5,"kind":"document"}}]}\n' "$id" ;;
      *'"method":"prepareMedia"'*)
        : > "$stage"
        printf '{"id":"%s","result":{"path":"%s","uploadID":"abc"}}\n' "$id" "$stage" ;;
      *'"method":"sendMedia"'*)
        case "$line" in
        *'"fileName":"test.txt"'*) [ "$(cat "$stage")" = prova ] || exit 2 ;;
        *'"fileName":"Immagine incollata.png"'*) [ "$(od -An -tx1 -N8 "$stage" | tr -d ' \n')" = 89504e470d0a1a0a ] || exit 2 ;;
        *) exit 3 ;;
        esac
        for field in '"uploadID":"abc"' '"replyToID":"original"' '"provider":"__provider__"'; do
            case "$line" in *"$field"*) ;; *) exit 3 ;; esac
        done
        case "$line" in
        *'Riprova'*) printf '{"id":"%s","error":"Errore demo"}\n' "$id" ;;
        *) printf '{"id":"%s","result":{}}\n' "$id" ;;
        esac ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) printf '{"id":"%s","result":{}}\n' "$id" ;;
      esac
    done
    """#
}
