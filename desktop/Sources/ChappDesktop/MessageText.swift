import AppKit
import SwiftUI

/// The text view and the non-text parts of a bubble offer the same message actions.
struct MessageAction: Identifiable {
    let title: String
    let symbol: String
    let enabled: Bool
    let perform: () -> Void
    var id: String { title }

    init(_ title: String, _ symbol: String, enabled: Bool = true, perform: @escaping () -> Void) {
        self.title = title
        self.symbol = symbol
        self.enabled = enabled
        self.perform = perform
    }
}

struct MessageText: View {
    let text: String
    let viewportHeight: CGFloat
    let actions: [MessageAction]
    let reply: () -> Void
    @State private var isVisible = false

    var body: some View {
        // Measure the whole thread for scrolling, but only allocate TextKit views
        // for visible messages and a small buffer on either side of the viewport.
        Group {
            if isVisible {
                SelectableMessageText(text: text, actions: actions, reply: reply)
            } else {
                Text(verbatim: text)
                    .font(.system(size: 14))
                    .lineSpacing(2)
            }
        }
        .fixedSize(horizontal: false, vertical: true)
        .onGeometryChange(for: Bool.self) { geometry in
            let frame = geometry.frame(in: .named("thread-viewport"))
            return frame.maxY >= -80 && frame.minY <= viewportHeight + 80
        } action: { isVisible = $0 }
    }
}

struct SelectableMessageText: NSViewRepresentable {
    let text: String
    let actions: [MessageAction]
    let reply: () -> Void
    @Environment(\.openURL) private var openURL

    func makeNSView(context: Context) -> TextView {
        let view = TextView()
        view.isEditable = false
        view.isSelectable = true
        view.drawsBackground = false
        view.textContainerInset = .zero
        view.textContainer?.lineFragmentPadding = 0
        view.textContainer?.widthTracksTextView = true
        view.isVerticallyResizable = false
        view.linkTextAttributes = [
            .foregroundColor: NSColor(Theme.accent),
            .underlineStyle: NSUnderlineStyle.single.rawValue,
        ]
        return view
    }

    func updateNSView(_ view: TextView, context: Context) {
        view.actions = actions
        view.reply = reply
        view.openLink = { openURL($0) }
        view.setMessage(text)
    }

    func sizeThatFits(_ proposal: ProposedViewSize, nsView: TextView, context: Context) -> CGSize? {
        nsView.measuredSize(width: proposal.width)
    }

    final class TextView: NSTextView {
        var actions: [MessageAction] = []
        var reply: (() -> Void)?
        var openLink: ((URL) -> Void)?

        func setMessage(_ text: String) {
            // Preserve selection across receipt, reaction and typing updates.
            guard string != text else { return }
            let attributed = NSMutableAttributedString(attributedString: MessageLinks.attributedText(text))
            let paragraph = NSMutableParagraphStyle()
            paragraph.lineSpacing = 2
            attributed.addAttributes([
                .font: NSFont.systemFont(ofSize: 14),
                .foregroundColor: NSColor(Theme.primary),
                .paragraphStyle: paragraph,
            ], range: NSRange(location: 0, length: attributed.length))
            textStorage?.setAttributedString(attributed)
        }

        func measuredSize(width: CGFloat?) -> CGSize {
            guard let textStorage else { return .zero }
            let bounds = CGSize(width: max(1, width ?? .greatestFiniteMagnitude), height: .greatestFiniteMagnitude)
            let size = textStorage.boundingRect(with: bounds, options: [.usesLineFragmentOrigin, .usesFontLeading]).size
            return CGSize(width: ceil(size.width), height: ceil(size.height))
        }

        override func clicked(onLink link: Any, at charIndex: Int) {
            if let url = link as? URL { openLink?(url) }
        }

        override func mouseDown(with event: NSEvent) {
            if event.clickCount == 2 {
                if link(at: event) == nil { reply?() }
                return
            }
            super.mouseDown(with: event)
        }

        private func link(at event: NSEvent) -> URL? {
            guard let layoutManager, let textContainer else { return nil }
            var point = convert(event.locationInWindow, from: nil)
            point.x -= textContainerOrigin.x
            point.y -= textContainerOrigin.y
            let glyph = layoutManager.glyphIndex(for: point, in: textContainer)
            guard glyph < layoutManager.numberOfGlyphs,
                  layoutManager.boundingRect(forGlyphRange: NSRange(location: glyph, length: 1),
                                             in: textContainer).contains(point) else { return nil }
            let index = layoutManager.characterIndexForGlyph(at: glyph)
            guard let textStorage, index < textStorage.length else { return nil }
            return textStorage.attribute(.link, at: index, effectiveRange: nil) as? URL
        }

        override func menu(for event: NSEvent) -> NSMenu? {
            let menu = NSMenu()
            menu.autoenablesItems = false
            if selectedRange().length > 0 {
                menu.addItem(withTitle: "Copia selezione", action: #selector(copy(_:)), keyEquivalent: "").target = self
            }
            if let url = link(at: event) {
                let item = menu.addItem(withTitle: "Copia link", action: #selector(copyLink(_:)), keyEquivalent: "")
                item.target = self
                item.representedObject = url
            }
            if !menu.items.isEmpty { menu.addItem(.separator()) }
            for action in actions {
                let item = menu.addItem(withTitle: action.title, action: #selector(performAction(_:)), keyEquivalent: "")
                item.target = self
                item.image = NSImage(systemSymbolName: action.symbol, accessibilityDescription: nil)
                item.isEnabled = action.enabled
                item.representedObject = action
            }
            return menu
        }

        @objc private func performAction(_ sender: NSMenuItem) {
            guard let action = sender.representedObject as? MessageAction, action.enabled else { return }
            action.perform()
        }

        @objc private func copyLink(_ sender: NSMenuItem) {
            guard let url = sender.representedObject as? URL else { return }
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(url.absoluteString, forType: .string)
        }
    }
}
