import AppKit
import SwiftUI

struct ConversationKeys: NSViewRepresentable {
    let isFocused: Bool
    let emoji: ComposerEmoji
    let pasteImage: () -> Bool
    let editLatest: () -> Bool
    let closeChat: () -> Bool

    func makeNSView(context: Context) -> MonitorView {
        MonitorView()
    }

    func updateNSView(_ view: MonitorView, context: Context) {
        view.isComposerFocused = isFocused
        view.emoji = emoji
        view.pasteImage = pasteImage
        view.editLatest = editLatest
        view.closeChat = closeChat
        view.scheduleEmojiRefresh()
    }

    static func dismantleNSView(_ view: MonitorView, coordinator: ()) {
        view.removeMonitor()
    }

    final class MonitorView: NSView {
        var isComposerFocused = false
        weak var emoji: ComposerEmoji?
        var pasteImage: (() -> Bool)?
        var editLatest: (() -> Bool)?
        var closeChat: (() -> Bool)?
        private var monitor: Any?
        private var editorObservers: [NSObjectProtocol] = []
        private var emojiRefreshScheduled = false
        private var consumedKey: UInt16?

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            removeMonitor()
            guard let window else { return }

            let center = NotificationCenter.default
            for name in [NSText.didChangeNotification, NSTextView.didChangeSelectionNotification] {
                editorObservers.append(center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
                    MainActor.assumeIsolated { self?.scheduleEmojiRefresh() }
                })
            }
            for name in [NSWindow.didBecomeKeyNotification, NSWindow.didResignKeyNotification] {
                editorObservers.append(center.addObserver(forName: name, object: window, queue: .main) { [weak self] _ in
                    MainActor.assumeIsolated { self?.scheduleEmojiRefresh() }
                })
            }
            scheduleEmojiRefresh()

            // Field editors consume navigation keys before SwiftUI sees them.
            // Only handle events delivered to this conversation's own window.
            monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
                guard let self, let window = self.window, event.window === window,
                      window.attachedSheet == nil else { return event }

                let modifiers = event.modifierFlags.intersection([.shift, .control, .option, .command])
                let editor = window.firstResponder as? NSTextView
                if modifiers == .command, event.charactersIgnoringModifiers?.lowercased() == "v", self.isComposerFocused,
                   let editor, !editor.hasMarkedText() {
                    if event.isARepeat { return self.consumedKey == event.keyCode ? nil : event }
                    self.consumedKey = self.pasteImage?() == true ? event.keyCode : nil
                    return self.consumedKey == nil ? event : nil
                }
                guard modifiers.isEmpty else { return event }

                if event.isARepeat, self.consumedKey == event.keyCode { return nil }
                if !event.isARepeat { self.consumedKey = nil }
                guard editor?.hasMarkedText() != true else { return event }
                if self.isComposerFocused, let editor, let key = self.emojiKey(for: event),
                   self.emoji?.handle(key, in: editor) == true {
                    switch key {
                    case .accept, .cancel: self.consumedKey = event.keyCode
                    case .previous, .next: break
                    }
                    return nil
                }

                guard !event.isARepeat else { return event }
                if event.charactersIgnoringModifiers == "\u{1b}" {
                    return self.closeChat?() == true ? nil : event
                }
                if event.specialKey == .upArrow, self.isComposerFocused, editor?.string.isEmpty == true {
                    return self.editLatest?() == true ? nil : event
                }
                return event
            }
        }

        private func emojiKey(for event: NSEvent) -> ComposerEmoji.Key? {
            if event.specialKey == .upArrow { return .previous }
            if event.specialKey == .downArrow { return .next }
            switch event.charactersIgnoringModifiers {
            case "\t", "\r", "\n", "\u{3}": return .accept
            case "\u{1b}": return .cancel
            default: return nil
            }
        }

        func scheduleEmojiRefresh() {
            guard !emojiRefreshScheduled else { return }
            emojiRefreshScheduled = true
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.emojiRefreshScheduled = false
                let active = self.isComposerFocused && self.window?.isKeyWindow == true
                    && self.window?.attachedSheet == nil
                self.emoji?.refresh(from: active ? self.window?.firstResponder as? NSTextView : nil)
            }
        }

        func removeMonitor() {
            if let monitor {
                NSEvent.removeMonitor(monitor)
                self.monitor = nil
            }
            for observer in editorObservers { NotificationCenter.default.removeObserver(observer) }
            editorObservers.removeAll()
            consumedKey = nil
        }
    }
}
