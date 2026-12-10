import AppKit
import Observation
import SwiftUI

struct EmojiCompletion: Equatable {
    let query: EmojiQuery
    let choices: [EmojiSuggestion]
    private(set) var index = 0

    var selected: EmojiSuggestion { choices[index] }

    mutating func move(by offset: Int) {
        index = (index + offset + choices.count) % choices.count
    }
}

@MainActor
@Observable
final class ComposerEmoji {
    enum Key {
        case previous, next, accept, cancel
    }

    private(set) var completion: EmojiCompletion?
    @ObservationIgnored private weak var editor: NSTextView?
    @ObservationIgnored private var dismissedQuery: EmojiQuery?

    func refresh(from editor: NSTextView?) {
        if self.editor !== editor {
            self.editor = editor
            dismissedQuery = nil
            clear()
        }
        guard let editor, editor.isEditable, !editor.hasMarkedText(),
              let query = EmojiQuery.find(in: editor.string, selection: editor.selectedRange()) else {
            dismissedQuery = nil
            clear()
            return
        }
        if query == completion?.query || query == dismissedQuery { return }
        dismissedQuery = nil
        let choices = EmojiCatalog.suggestions(for: query.prefix)
        if choices.isEmpty {
            clear()
        } else {
            completion = EmojiCompletion(query: query, choices: choices)
        }
    }

    func handle(_ key: Key, in editor: NSTextView) -> Bool {
        refresh(from: editor)
        guard var completion else { return false }
        switch key {
        case .previous:
            completion.move(by: -1)
            self.completion = completion
        case .next:
            completion.move(by: 1)
            self.completion = completion
        case .accept:
            choose(completion.selected)
        case .cancel:
            dismiss()
        }
        return true
    }

    func acceptSelection() -> Bool {
        guard let editor, editor.window?.firstResponder === editor else { return false }
        return handle(.accept, in: editor)
    }

    func choose(_ suggestion: EmojiSuggestion) {
        guard let editor, editor.isEditable, editor.window?.firstResponder === editor, !editor.hasMarkedText(),
              let completion,
              EmojiQuery.find(in: editor.string, selection: editor.selectedRange()) == completion.query else { return }
        clear()
        // The native editing path updates the caret, undo history, and SwiftUI's text binding.
        editor.insertText(suggestion.glyph, replacementRange: completion.query.range)
    }

    func dismiss() {
        if let completion { dismissedQuery = completion.query }
        clear()
    }

    private func clear() {
        if completion != nil { completion = nil }
    }
}

struct EmojiPickerButton: View {
    let emoji: ComposerEmoji
    let focus: () -> Void

    var body: some View {
        Button {
            emoji.dismiss()
            focus()
            Task { @MainActor in
                await Task.yield()
                NSApp.orderFrontCharacterPalette(nil)
            }
        } label: {
            Image(systemName: "face.smiling")
                .font(.system(size: 16, weight: .medium))
                .foregroundStyle(Theme.secondary)
                .frame(width: 31, height: 35)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help("Emoji (⌃⌘Spazio)")
        .accessibilityLabel("Mostra emoji")
    }
}

struct EmojiSuggestionList: View {
    let emoji: ComposerEmoji

    var body: some View {
        if let completion = emoji.completion {
            VStack(alignment: .leading, spacing: 2) {
                ForEach(completion.choices) { suggestion in
                    let selected = suggestion.id == completion.selected.id
                    Button { emoji.choose(suggestion) } label: {
                        HStack(spacing: 9) {
                            Text(suggestion.glyph)
                                .font(.system(size: 17))
                                .accessibilityHidden(true)
                            Text(suggestion.title)
                                .font(.system(size: 12, weight: selected ? .semibold : .regular))
                                .foregroundStyle(Theme.primary)
                            Spacer(minLength: 0)
                        }
                        .padding(.horizontal, 7)
                        .frame(height: 27)
                        .background(selected ? Theme.selection : .clear, in: RoundedRectangle(cornerRadius: 5))
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .focusable(false)
                    .accessibilityAddTraits(selected ? .isSelected : [])
                }
            }
            .padding(4)
            .frame(width: 215)
            .background(Theme.input, in: RoundedRectangle(cornerRadius: 9))
            .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(Theme.frame, lineWidth: 1))
            .accessibilityElement(children: .contain)
            .accessibilityLabel("Suggerimenti emoji")
        }
    }
}
