@testable import ChappDesktop
import AppKit
import SwiftUI
import Testing

struct ConversationLayoutTests {
    @Test @MainActor
    func openingVariableHeightHistoryDrawsMessagesAtTheBottom() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
        let messages = (1...200).map { i -> [String: Any] in
            let body = i < 10 ? String(repeating: "Riga lunga\n", count: 80) : "Messaggio \(i)"
            return ["id": String(i), "sender": "Ada", "time": 1_800_000_000 + i * 120,
                    "text": body, "outgoing": false]
        }
        try JSONSerialization.data(withJSONObject: messages).write(to: directory.appendingPathComponent("messages.json"))
        let bridge = EngineBridge(helperOverride: helper)
        let model = InboxModel(bridge: bridge)
        _ = NSApplication.shared
        let frame = NSRect(x: -5000, y: -5000, width: 1576, height: 920)
        let window = NSWindow(contentRect: frame, styleMask: [.borderless], backing: .buffered, defer: false)
        let view = NSHostingView(rootView: InboxView(model: model).frame(width: frame.width, height: frame.height))
        window.contentView = view
        window.orderBack(nil)
        defer { window.orderOut(nil) }
        model.start()
        let deadline = ContinuousClock.now.advanced(by: .seconds(3))
        while model.messages.isEmpty && ContinuousClock.now < deadline {
            try await Task.sleep(for: .milliseconds(10))
        }
        try #require(model.messages.count == 200)
        try await Task.sleep(for: .milliseconds(300))
        // Restrict sampling to the thread, away from the title, composer and jump button.
        let rect = NSRect(x: 490, y: 130, width: 962, height: 690)
        let bitmap = try #require(view.bitmapImageRepForCachingDisplay(in: rect))
        view.cacheDisplay(in: rect, to: bitmap)
        let background = bitmap.colorAt(x: 2, y: 5)
        let rendered = stride(from: 2, to: bitmap.pixelsHigh, by: 12).contains { y in
            stride(from: 2, to: bitmap.pixelsWide, by: 12).contains { x in
                bitmap.colorAt(x: x, y: y) != background
            }
        }
        #expect(rendered, "Loaded messages must be visible in the conversation")
        let textViews = Self.messageTextViews(in: view)
        #expect(textViews.count < model.messages.count, "Offscreen history should not require a text view per message")
        let latest = try #require(textViews.first { $0.string == "Messaggio 200" })
        #expect(latest.isSelectable && !latest.isEditable)
        let selection = NSRange(location: 0, length: 9)
        latest.setSelectedRange(selection)
        latest.setMessage(latest.string)
        #expect(latest.selectedRange() == selection)
        bridge.onDisconnect = nil
        _ = try? await bridge.request("quit-fixture", as: EmptyResult.self)
    }

    @MainActor
    private static func messageTextViews(in view: NSView) -> [SelectableMessageText.TextView] {
        if let text = view as? SelectableMessageText.TextView { return [text] }
        return view.subviews.flatMap { messageTextViews(in: $0) }
    }

    private static let fixture = #"""
    #!/bin/sh
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        printf '{"id":"%s","result":{"mode":"demo","chats":[{"id":"a","provider":"whatsapp","title":"A","preview":"Ultimo","time":1,"unread":0}]}}\n' "$id" ;;
      *'"method":"messages"'*)
        printf '{"id":"%s","result":' "$id"
        cat "$(dirname "$0")/messages.json"
        printf '}\n' ;;
      *'"method":"quit-fixture"'*) exit 0 ;;
      *) printf '{"id":"%s","result":{}}\n' "$id" ;;
      esac
    done
    """#
}
