import SwiftUI

struct MessageReactionPicker: View {
    let selected: Set<String>
    let onChoose: (String) -> Void

    @State private var showsCatalog = false
    @State private var query = ""
    @FocusState private var searchFocused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 4) {
                ForEach(EmojiCatalog.quickReactions, content: choice)
                Button {
                    showsCatalog.toggle()
                } label: {
                    Image(systemName: showsCatalog ? "minus" : "plus")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(Theme.accent)
                        .frame(width: 32, height: 32)
                        .background(Theme.selection, in: Circle())
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .help(catalogLabel)
                .accessibilityLabel(catalogLabel)
            }
            if showsCatalog { catalog }
        }
        .padding(9)
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Scegli una reazione")
    }

    private var catalogLabel: String { showsCatalog ? "Nascondi altre emoji" : "Altre emoji" }

    private var catalog: some View {
        let results = EmojiCatalog.reactionChoices(for: query)
        return VStack(alignment: .leading, spacing: 8) {
            Divider()
            TextField("Cerca emoji", text: $query)
                .textFieldStyle(.roundedBorder)
                .focused($searchFocused)
                .task {
                    await Task.yield()
                    if !Task.isCancelled { searchFocused = true }
                }
            if results.isEmpty {
                Text("Nessuna emoji trovata")
                    .font(.system(size: 12))
                    .foregroundStyle(Theme.secondary)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVGrid(columns: Array(repeating: GridItem(.fixed(32), spacing: 2), count: 7), spacing: 2) {
                        ForEach(results, content: choice)
                    }
                    .frame(maxWidth: .infinity)
                }
            }
        }
        .frame(width: 248, height: 162)
    }

    private func choice(_ emoji: EmojiSuggestion) -> some View {
        ReactionChoiceButton(emoji: emoji, selected: selected.contains(emoji.glyph)) { onChoose(emoji.glyph) }
    }
}

private struct ReactionChoiceButton: View {
    let emoji: EmojiSuggestion
    let selected: Bool
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        Button(action: action) {
            Text(emoji.glyph)
                .font(.system(size: 20))
                .frame(width: 32, height: 32)
                .background(selected || hovered ? Theme.selection : .clear, in: RoundedRectangle(cornerRadius: 8))
                .overlay(alignment: .bottomTrailing) {
                    if selected {
                        Image(systemName: "checkmark.circle.fill")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(Theme.accent)
                            .padding(1)
                    }
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .onHover { hovered = $0 }
        .help(actionLabel)
        .accessibilityLabel(actionLabel)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }

    private var actionLabel: String {
        selected ? "Rimuovi la reazione \(emoji.title)" : "Reagisci con \(emoji.title)"
    }
}

struct MessageReactionChips: View {
    let reactions: [MessageReaction]
    let outgoing: Bool
    let maxWidth: CGFloat
    let action: (String) -> Void

    var body: some View {
        ReactionChipLayout(trailing: outgoing, maxWidth: maxWidth) {
            ForEach(reactions) { reaction in
                let name = EmojiCatalog.title(for: reaction.emoji)
                let label = reaction.mine ? "Rimuovi la reazione \(name)" : "Reagisci con \(name)"
                Button { action(reaction.emoji) } label: {
                    HStack(spacing: 4) {
                        Text(reaction.emoji)
                            .font(.system(size: 13))
                        Text(reaction.count, format: .number)
                            .font(.system(size: 11, weight: reaction.mine ? .semibold : .medium))
                            .monospacedDigit()
                        if reaction.mine {
                            Image(systemName: "checkmark")
                                .font(.system(size: 8, weight: .semibold))
                        }
                    }
                    .foregroundStyle(reaction.mine ? Theme.accent : Theme.secondary)
                    .padding(.horizontal, 7)
                    .frame(height: 24)
                    .background(reaction.mine ? Theme.selection : Theme.list, in: Capsule())
                    .overlay(Capsule().strokeBorder(reaction.mine ? Theme.accent : Theme.frame, lineWidth: 1))
                    .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .help(label)
                .accessibilityLabel(label)
                .accessibilityValue(Text(reaction.count == 1 ? "1 reazione" : "\(reaction.count) reazioni"))
                .accessibilityAddTraits(reaction.mine ? .isSelected : [])
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Reazioni")
    }
}

private struct ReactionChipLayout: Layout {
    let trailing: Bool
    let maxWidth: CGFloat
    private let spacing: CGFloat = 4

    private struct Row {
        var indices: Range<Int>
        var width: CGFloat
        var height: CGFloat
    }

    func makeCache(subviews: Subviews) -> [CGSize] {
        subviews.map { $0.sizeThatFits(.unspecified) }
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout [CGSize]) -> CGSize {
        let rows = rows(for: cache, width: min(proposal.width ?? maxWidth, maxWidth))
        return CGSize(width: rows.map(\.width).max() ?? 0,
                      height: rows.map(\.height).reduce(0, +) + spacing * CGFloat(max(0, rows.count - 1)))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout [CGSize]) {
        var y = bounds.minY
        for row in rows(for: cache, width: bounds.width) {
            var x = trailing ? bounds.maxX - row.width : bounds.minX
            for index in row.indices {
                let size = cache[index]
                subviews[index].place(at: CGPoint(x: x, y: y), anchor: .topLeading, proposal: ProposedViewSize(size))
                x += size.width + spacing
            }
            y += row.height + spacing
        }
    }

    private func rows(for sizes: [CGSize], width: CGFloat) -> [Row] {
        var rows: [Row] = []
        for (index, size) in sizes.enumerated() {
            if var row = rows.last, row.width + spacing + size.width <= width {
                row.indices = row.indices.lowerBound..<(index + 1)
                row.width += spacing + size.width
                row.height = max(row.height, size.height)
                rows[rows.count - 1] = row
            } else {
                rows.append(Row(indices: index..<(index + 1), width: size.width, height: size.height))
            }
        }
        return rows
    }
}
