@testable import ChappDesktop
import AppKit
import Foundation
import SwiftUI
import Testing

struct EmojiTests {
    @Test
    func replacesTheWholeWordAtACaretInsideMultilineUnicodeText() throws {
        let text = "👩‍💻 Ciao\nPrendi :thumbs_up: per favore"
        let caret = ("👩‍💻 Ciao\nPrendi :thu" as NSString).length
        let query = try #require(EmojiQuery.find(in: text, selection: NSRange(location: caret, length: 0)))

        #expect(query.prefix == "thu")
        #expect((text as NSString).substring(with: query.range) == ":thumbs_up:")
        #expect((text as NSString).replacingCharacters(in: query.range, with: "👍")
                == "👩‍💻 Ciao\nPrendi 👍 per favore")
    }

    @Test(arguments: [":", "12:30", "https:smile", "::smile", ":_smile", "👩‍💻 testo"])
    func ignoresColonsThatAreNotEmojiShortcodes(_ text: String) {
        let selection = NSRange(location: (text as NSString).length, length: 0)
        #expect(EmojiQuery.find(in: text, selection: selection) == nil)
    }

    @Test
    func leavesExistingSelectionAlone() {
        let text = "Ciao :smile"
        #expect(EmojiQuery.find(in: text, selection: NSRange(location: 6, length: 5)) == nil)
    }

    @Test
    func supportsItalianAndEnglishNamesAndNavigatesTheSuggestions() throws {
        #expect(EmojiCatalog.suggestions(for: "CAFFÈ").first?.glyph == "☕")
        #expect(EmojiCatalog.suggestions(for: "coffee").first?.glyph == "☕")
        #expect(EmojiCatalog.suggestions(for: "thumbs_up").first?.glyph == "👍")
        #expect(EmojiCatalog.suggestions(for: "pollice_su").first?.glyph == "👍")
        #expect(EmojiCatalog.suggestions(for: "pollice").contains { $0.glyph == "👍" })
        #expect(EmojiCatalog.suggestions(for: "cuore").first?.glyph == "❤️")
        #expect(EmojiCatalog.suggestions(for: "heart").first?.glyph == "❤️")
        #expect(EmojiCatalog.suggestions(for: "zz0ignoto").isEmpty)

        let query = try #require(EmojiQuery.find(in: ":cu", selection: NSRange(location: 3, length: 0)))
        let choices = EmojiCatalog.suggestions(for: query.prefix)
        try #require(choices.count > 1)
        var completion = EmojiCompletion(query: query, choices: choices)
        #expect(completion.selected == choices[0])
        completion.move(by: -1)
        #expect(completion.selected == choices.last)
        completion.move(by: 1)
        #expect(completion.selected == choices[0])
    }

    @Test
    func reactionPickerOffersUniqueQuickChoicesAndSearchableEmoji() {
        let quick = EmojiCatalog.quickReactions
        let additional = EmojiCatalog.reactionChoices(for: "")
        let ids = (quick + additional).map(\.id)

        #expect(quick.map(\.glyph) == ["👍", "❤️", "😂", "😮", "😢", "🙏"])
        #expect(additional.contains { $0.glyph == "☕" })
        #expect(Set(quick.map(\.id)).isDisjoint(with: additional.map(\.id)))
        #expect(Set(ids).count == ids.count)
        #expect(EmojiCatalog.reactionChoices(for: "  CAFFÈ  ").first?.glyph == "☕")
        #expect(EmojiCatalog.reactionChoices(for: "❤️").map(\.glyph) == ["❤️"])
        #expect(EmojiCatalog.reactionChoices(for: "zz0ignoto").isEmpty)
    }

    @Test @MainActor
    func nativeComposerAcceptsEmojiAtTheCaretWithoutSubmitting() async throws {
        _ = NSApplication.shared
        let state = EditorState()
        let rectangle = NSRect(x: -5000, y: -5000, width: 320, height: 110)
        let window = EditorWindow(contentRect: rectangle, styleMask: [.borderless], backing: .buffered, defer: false)
        window.contentView = NSHostingView(rootView: EditorProbe(state: state))
        window.orderBack(nil)
        defer { window.orderOut(nil) }

        try await waitUntil("focus") { window.firstResponder is NSTextView }
        let editor = try #require(window.firstResponder as? NSTextView)
        let caret = ("Prendi :thu" as NSString).length
        editor.setSelectedRange(NSRange(location: caret, length: 0))
        state.emoji.refresh(from: editor)
        #expect(state.emoji.completion?.selected.glyph == "👍")

        #expect(state.emoji.handle(.accept, in: editor))
        try await waitUntil("native insertion") { state.text == "Prendi 👍 per favore" }
        #expect(state.submissions == 0)
        #expect(editor.selectedRange() == NSRange(location: ("Prendi 👍" as NSString).length, length: 0))
    }

    @MainActor
    private func waitUntil(_ stage: String, _ condition: () -> Bool) async throws {
        let deadline = ContinuousClock.now.advanced(by: .seconds(2))
        while !condition() && ContinuousClock.now < deadline {
            try await Task.sleep(for: .milliseconds(5))
        }
        try #require(condition(), "Stage: \(stage)")
    }

    private final class EditorWindow: NSWindow {
        override var canBecomeKey: Bool { true }
    }

    @MainActor @Observable
    fileprivate final class EditorState {
        var text = "Prendi :thumbs_up per favore"
        var submissions = 0
        let emoji = ComposerEmoji()
    }

    private struct EditorProbe: View {
        @Bindable var state: EditorState
        @FocusState private var focused: Bool

        var body: some View {
            TextField("Scrivi un messaggio", text: $state.text, axis: .vertical)
                .focused($focused)
                .onKeyPress(.return, phases: .down) { _ in
                    state.submissions += 1
                    return .handled
                }
                .task { focused = true }
        }
    }
}
