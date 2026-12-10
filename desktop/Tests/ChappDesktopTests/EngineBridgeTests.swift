@testable import ChappDesktop
import Foundation
import Testing

struct EngineBridgeTests {
    @Test @MainActor
    func testRequestsEventsAndReconnect() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }

        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)

        let bridge = EngineBridge(helperOverride: helper)
        var incoming: [IncomingMessage] = []
        bridge.onIncoming = { incoming.append($0) }
        var events = 0
        bridge.onChange = { events += 1 }

        let snapshot = try await bridge.request("snapshot", as: Snapshot.self)
        #expect(snapshot.mode == .demo)
        #expect(snapshot.accounts.first?.provider == .telegram)
        #expect(snapshot.chats.first?.typingStatus == "Lia sta scrivendo…")
        #expect(snapshot.chats.first?.messageRevision == 19)
        #expect(snapshot.chats.first?.readPending == true)
        #expect(events == 1)
        #expect(incoming.map(\.messageID) == ["11", "12"])
        #expect(incoming.first?.chat == ChatKey(provider: .telegram, rawID: "demo-chat"))

        let chat = ChatKey(provider: .telegram, rawID: "demo-chat")
        let messages = try await bridge.request("messages", chat: chat, as: [Message].self)
        #expect(messages.first?.text == "Caffè ☕️")
        #expect(messages.first?.time == 1_800_000_000)
        #expect(messages.first?.avatarID == "sender-42")

        let avatarLoader = AvatarLoader(bridge: bridge)
        let sender = ChatKey(provider: .telegram, rawID: "sender-42")
        async let headerAvatar = avatarLoader.image(for: sender)
        async let sidebarAvatar = avatarLoader.image(for: sender)
        let (header, sidebar) = try await (headerAvatar, sidebarAvatar)
        #expect(header?.width == 48)
        #expect(header?.height == 96)
        #expect(sidebar === header)
        #expect(try await avatarLoader.image(for: sender) === header)
        let otherProvider = ChatKey(provider: .whatsapp, rawID: sender.rawID)
        #expect(try await avatarLoader.image(for: otherProvider) == nil)

        _ = try await bridge.request("send", chat: chat, text: "prima riga\nseconda riga", as: EmptyResult.self)

        _ = try await bridge.request("read", chat: chat, throughID: "m1", as: EmptyResult.self)
        _ = try await bridge.request("setMute", chat: chat, mutedUntil: -1, as: EmptyResult.self)
        _ = try await bridge.request("setMute", chat: chat, mutedUntil: 0, as: EmptyResult.self)
        _ = try await bridge.request("setPinned", chat: chat, active: true, as: EmptyResult.self)
        _ = try await bridge.request("setPinned", chat: chat, active: false, as: EmptyResult.self)
        bridge.setForeground(true)
        bridge.setTyping(true, chat: chat)
        bridge.setTyping(false, chat: chat)
        bridge.setForeground(false)
        _ = try await bridge.request("check-activity-fixture", as: EmptyResult.self)

        await expectDisconnect(bridge)

        let restarted = try await bridge.request("snapshot", as: Snapshot.self)
        #expect(restarted.mode == .demo)
        #expect(events == 2)

        await expectDisconnect(bridge)
    }

    @MainActor
    private func expectDisconnect(_ bridge: EngineBridge) async {
        do {
            _ = try await bridge.request("quit-fixture", as: EmptyResult.self)
            Issue.record("Closing the request pipe should fail the in-flight request")
        } catch EngineBridge.Failure.stopped {
        } catch {
            Issue.record("Unexpected disconnect error: \(error)")
        }
    }

    private static let fixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    foreground=0
    typing=0
    avatars=0
    mutes=0
    pins=0
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '%s\n' '{"event":"incoming","provider":"telegram","chatID":"demo-chat","messageID":"11","title":"Studio","sender":"Lia","text":"Uno"}'
        printf '%s\n' '{"event":"incoming","provider":"telegram","chatID":"demo-chat","messageID":"12","title":"Studio","sender":"Lia","text":"Due"}'
        printf '{"event":"changed"}\n{"id":"%s",' "$id"
        printf '"result":{"mode":"demo","accounts":[{"provider":"telegram","state":"ready"}],"chats":[{"id":"demo-chat","provider":"telegram","title":"Lia","preview":"Caffè","time":1800000000,"unread":1,"typing":["Lia"],"messageRevision":19,"readPending":true}]}}\n'
        ;;
      *'"method":"messages"'*)
        case "$line" in *'"chatID":"demo-chat"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"provider":"telegram"'*) ;; *) exit 2 ;; esac
        printf '{"id":"%s","result":[{"id":"m1","chatID":"demo-chat","text":"Caffè ☕️","sender":"Lia","avatarID":"sender-42","time":1800000000,"outgoing":false}]}\n' "$id"
        ;;
      *'"method":"avatar"'*)
        case "$line" in *'"chatID":"sender-42"'*) ;; *) exit 2 ;; esac
        case "$line" in
          *'"provider":"telegram"'*)
            [ "$avatars" -eq 0 ] || exit 2
            avatars=1
            printf '{"id":"%s","result":{"image":"iVBORw0KGgoAAAANSUhEUgAAAHgAAADwCAIAAABE5TcwAAABt0lEQVR4nO3QQQkAIADAQKPZxAD2/9tCYR4swLgx99KFxvODTwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVqBBtwINuhVo0K1Ag24FGnQr0KBbgQbdCjToVgcVVuvNg6w9ywAAAABJRU5ErkJggg=="}}\n' "$id"
            ;;
          *'"provider":"whatsapp"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
          *) exit 2 ;;
        esac
        ;;
      *'"method":"send"'*)
        case "$line" in *'"text":"prima riga\nseconda riga"'*) ;; *) exit 2 ;; esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"read"'*)
        case "$line" in *'"throughID":"m1"'*) ;; *) exit 2 ;; esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"setMute"'*|*'"method":"setPinned"'*)
        case "$line" in *'"chatID":"demo-chat"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"provider":"telegram"'*) ;; *) exit 2 ;; esac
        case "$line" in
          *'"method":"setMute"'*)
            case "$line:$mutes" in
              *'"mutedUntil":-1'*':0') mutes=1 ;;
              *'"mutedUntil":0'*':1') mutes=2 ;;
              *) exit 2 ;;
            esac
            ;;
          *'"method":"setPinned"'*)
            case "$line:$pins" in
              *'"active":true'*':0') pins=1 ;;
              *'"active":false'*':1') pins=2 ;;
              *) exit 2 ;;
            esac
            ;;
        esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"foreground"'*)
        case "$line" in *'"text":'*|*'"throughID":'*|*'"chatID":'*|*'"provider":'*) exit 2 ;; esac
        case "$line:$foreground" in
          *'"active":true'*':0') foreground=1 ;;
          *'"active":false'*':1') foreground=2 ;;
          *) exit 2 ;;
        esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"typing"'*)
        [ "$foreground" -eq 1 ] || exit 2
        case "$line" in *'"text":'*|*'"throughID":'*) exit 2 ;; esac
        case "$line" in *'"chatID":"demo-chat"'*) ;; *) exit 2 ;; esac
        case "$line" in *'"provider":"telegram"'*) ;; *) exit 2 ;; esac
        case "$line:$typing" in
          *'"active":true'*':0') typing=1 ;;
          *'"active":false'*':1') typing=2 ;;
          *) exit 2 ;;
        esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"check-activity-fixture"'*)
        [ "$typing:$foreground" = "2:2" ] || exit 2
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) printf '{"id":"%s","error":"Unexpected method"}\n' "$id" ;;
      esac
    done
    """#
}
