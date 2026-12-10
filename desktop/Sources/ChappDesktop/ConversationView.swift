import AppKit
import QuickLook
import SwiftUI

struct ConversationView: View {
    let chat: Chat
    let model: InboxModel
    let focusRequest: UUID?

    @Environment(\.controlActiveState) private var windowState
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @FocusState private var composerFocused: Bool
    @State private var composerEmoji = ComposerEmoji()
    @State private var atBottom = false
    @State private var visibleLatestID: String?
    @State private var laidOutLastID: String?
    @State private var highlightedMessageID: String?
    @State private var reactionPickerMessageID: String?
    @State private var previewURL: URL?
    @State private var draggingFile = false
    @State private var stickerToResend: String?

    private var edit: InboxModel.MessageEdit? { model.edits[chat.id] }
    private var reply: InboxModel.MessageReply? { model.replies[chat.id] }
    private var attachment: MediaDraft? { model.attachments[chat.id] }

    private var draft: Binding<String> {
        Binding(get: { model.drafts[chat.id] ?? "" }, set: { value in
            guard model.selection == chat.id, model.edits[chat.id] == nil,
                  model.drafts[chat.id] != value else { return }
            model.drafts[chat.id] = value
            if canSignalTyping && !value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                model.composerEdited(chat.id)
            } else {
                model.stopTyping(for: chat.id)
            }
        })
    }

    private var composerText: Binding<String> {
        guard let edit else { return draft }
        return Binding(get: {
            guard let current = model.edits[chat.id], current.token == edit.token else { return edit.text }
            return current.text
        }, set: { model.updateEdit($0, in: chat.id, token: edit.token) })
    }

    private var canSubmit: Bool {
        guard model.connectionError == nil else { return false }
        if let edit { return edit.canSave }
        return (attachment != nil || !draft.wrappedValue.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            && !model.sending.contains(chat.id)
    }

    private var submitting: Bool { edit?.saving ?? model.sending.contains(chat.id) }

    var body: some View {
        attachmentDropTarget
        .background(Theme.paper)
        .quickLookPreview($previewURL)
        .alert("Inviare di nuovo lo sticker?", isPresented: Binding(
            get: { stickerToResend != nil },
            set: { if !$0 { stickerToResend = nil } }
        ), presenting: stickerToResend) { messageID in
            Button("Invia") { model.resendSticker(messageID, in: chat.id) }
            Button("Annulla", role: .cancel) {}
        } message: { _ in
            Text("Lo sticker verrà inviato a \(chat.displayTitle).")
        }
        .background {
            ConversationKeys(isFocused: composerFocused, emoji: composerEmoji, pasteImage: {
                model.attachPastedImage(from: NSPasteboard.general.pasteboardItems, in: chat.id)
            }, editLatest: editLatest) {
                guard model.selection == chat.id, model.accountSheet == nil else { return false }
                if reactionPickerMessageID != nil {
                    reactionPickerMessageID = nil
                    return true
                }
                if let reply, model.cancelReply(in: chat.id, token: reply.token) { return true }
                model.select(nil)
                return true
            }
        }
        .task(id: focusRequest) {
            guard focusRequest != nil else { return }
            await Task.yield()
            if !Task.isCancelled, model.selection == chat.id, model.accountSheet == nil {
                composerFocused = true
            }
        }
        .task(id: readCandidate) { await markVisibleMessagesRead() }
        .onChange(of: edit?.token) { _, token in focusComposer(editToken: token) }
        .onChange(of: edit?.saving) { wasSaving, saving in
            if wasSaving == true, saving == false { focusComposer(editToken: edit?.token) }
        }
        .onChange(of: canSignalTyping) { _, canSignal in
            if !canSignal { model.stopTyping(for: chat.id) }
        }
        .onDisappear { model.stopTyping(for: chat.id) }
    }

    private var attachmentDropTarget: some View {
        VStack(spacing: 0) {
            header
            Rectangle().fill(Theme.frame).frame(height: 1)
            thread
            quoteNavigationStatus
            reactionStatus
            composer
        }
        .dropDestination(for: URL.self) { urls, _ in
            guard edit == nil, !submitting, urls.count == 1, let url = urls.first, url.isFileURL else { return false }
            attach(url)
            return true
        } isTargeted: { draggingFile = $0 }
        .overlay {
            if draggingFile && edit == nil && !submitting {
                RoundedRectangle(cornerRadius: 14)
                    .strokeBorder(Theme.accent, style: StrokeStyle(lineWidth: 2, dash: [7]))
                    .padding(7)
                    .allowsHitTesting(false)
            }
        }
    }

    private var readCandidate: ReadCandidate? {
        guard windowState == .key, model.isForeground, model.accountSheet == nil, model.hasOpenedSelection,
              model.connectionError == nil, !model.loadingMessages, !model.loadingQuotedMessage,
              !model.isViewingHistory, chat.awaitsReadAcknowledgment,
              let latest = model.messages.last, visibleLatestID == latest.id else { return nil }
        return ReadCandidate(message: latest.id, unread: chat.unread, needsSync: chat.needsReadSync == true)
    }

    private struct ReadCandidate: Equatable {
        let message: String
        let unread: Int
        let needsSync: Bool
    }

    private func markVisibleMessagesRead() async {
        guard let candidate = readCandidate else { return }
        while !Task.isCancelled {
            guard let delay = await model.markVisibleChatRead(chat.id, throughID: candidate.message) else { return }
            do { try await Task.sleep(for: delay) } catch { return }
        }
    }

    private var canSignalTyping: Bool {
        chat.provider.sendsTyping && composerFocused && windowState == .key && model.isForeground && model.accountSheet == nil
            && model.connectionError == nil && model.account(chat.provider)?.state == "ready"
            && edit == nil && !model.sending.contains(chat.id)
    }

    private var header: some View {
        HStack(spacing: 13) {
            PeerAvatar(peer: chat.id, name: chat.displayTitle, size: 40, model: model)
            VStack(alignment: .leading, spacing: 4) {
                Text(chat.displayTitle)
                    .font(.system(size: 17, weight: .semibold))
                    .lineLimit(1)
                    .accessibilityAddTraits(.isHeader)
                HStack(spacing: 8) {
                    Label { Text(chat.provider.name) } icon: { ProviderMark(provider: chat.provider, size: 14) }
                        .foregroundStyle(Theme.secondary)
                    if chat.readPending == true,
                       model.connectionError != nil || model.account(chat.provider)?.state != "ready" {
                        Label("Lettura da sincronizzare", systemImage: "arrow.clockwise")
                            .foregroundStyle(Theme.secondary)
                            .lineLimit(1)
                    }
                }
                .font(.system(size: 11, weight: .medium))
            }
            Spacer(minLength: 10)

            Button {
                model.manage(chat.provider)
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 34, height: 34)
                    .background(Theme.list, in: RoundedRectangle(cornerRadius: 9))
            }
            .buttonStyle(.plain)
            .help("Account \(chat.provider.name)")
            .accessibilityLabel("Account \(chat.provider.name)")
        }
        .padding(.horizontal, 26)
        .padding(.top, 37)
        .padding(.bottom, 15)
    }

    @ViewBuilder
    private var thread: some View {
        if model.messages.isEmpty {
            VStack {
                if model.loadingMessages {
                    ProgressView().accessibilityLabel("Caricamento dei messaggi")
                } else if let error = model.threadError {
                    EmptyPanel(symbol: "exclamationmark.bubble", title: "Messaggi non disponibili", message: error)
                    Button("Riprova") { model.reloadThread() }
                        .buttonStyle(.bordered)
                } else {
                    EmptyPanel(symbol: "bubble.left", title: "Nessun messaggio",
                               message: "Puoi iniziare a scrivere qui sotto.")
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            GeometryReader { viewport in
                ScrollViewReader { proxy in
                    ScrollView {
                        // The engine bounds each page to 200 messages (201 around a quote).
                        // Measure the actual row heights before anchoring the scroll view.
                        // LazyVStack can estimate the bottom beyond all rendered rows.
                        VStack(spacing: 0) {
                            let messages = model.messages
                            let lastMessageID = messages.last?.id
                            ForEach(Array(messages.enumerated()), id: \.element.id) { i, message in
                                let previous = i > 0 ? messages[i - 1] : nil
                                let newDay = previous.map { !ChatTime.sameDay($0.time, message.time) } ?? true
                                let grouped = !newDay && previous?.sender == message.sender
                                    && previous?.avatarID == message.avatarID
                                    && previous?.outgoing == message.outgoing
                                    && message.time - (previous?.time ?? 0) < 300
                                if newDay && message.time > 0 {
                                    dateDivider(message.time)
                                }
                                MessageBubble(message: message, chat: chat.id, model: model, grouped: grouped,
                                              viewportHeight: viewport.size.height,
                                              highlighted: highlightedMessageID == message.id,
                                              editEnabled: !submitting && (edit == nil || edit?.messageID == message.id),
                                              replyEnabled: edit == nil && !submitting,
                                              reactionPickerPresented: reactionPicker(for: message.id),
                                              onEdit: { editMessage(message.id) },
                                              onReply: { replyToMessage(message.id) },
                                              onResendSticker: { stickerToResend = message.id },
                                              onOpenQuote: openQuote, preview: { url in
                                                  if model.selection == chat.id { previewURL = url }
                                              })
                                    .padding(.top, grouped ? 4 : 12)
                                    .id(InboxModel.ThreadScrollTarget.message(message.id))
                            }
                            Color.clear
                                .frame(height: 13)
                                .id(InboxModel.ThreadScrollTarget.latest)
                                .onGeometryChange(for: TailVisibility.self) { geometry in
                                    let messageBottom = geometry.frame(in: .named("thread-viewport")).minY
                                    return TailVisibility(
                                        lastID: lastMessageID,
                                        atBottom: messageBottom <= viewport.size.height + 24,
                                        messageID: messageBottom <= viewport.size.height ? lastMessageID : nil
                                    )
                                } action: { tail in
                                    // A tall attachment can move the bottom by several hundred
                                    // points. Scroll only once its full frame has been measured.
                                    let appended = laidOutLastID != nil && laidOutLastID != tail.lastID
                                    let follow = atBottom || model.messages.last?.outgoing == true
                                    laidOutLastID = tail.lastID
                                    atBottom = tail.atBottom
                                    visibleLatestID = tail.messageID
                                    if appended && follow && !tail.atBottom && !model.isViewingHistory && !model.loadingQuotedMessage {
                                        scrollToLatest(using: proxy)
                                    }
                                }
                                .accessibilityHidden(true)
                        }
                        .padding(.horizontal, 26)
                        .padding(.top, 8)
                        .frame(maxWidth: 850)
                        .frame(maxWidth: .infinity)
                    }
                    .coordinateSpace(name: "thread-viewport")
                    .defaultScrollAnchor(model.isViewingHistory ? nil : .bottom)
                    .accessibilityLabel("Messaggi in \(chat.displayTitle)")
                    .task(id: model.threadScrollRequest) {
                        await applyThreadScrollRequest(using: proxy)
                    }
                    .overlay(alignment: .bottomTrailing) {
                        if model.isViewingHistory || (!atBottom && model.messages.count > 4) {
                            jumpButton
                        }
                    }
                }
                .id(model.recentPageID)
            }
        }
    }

    private struct TailVisibility: Equatable {
        let lastID: String?
        let atBottom: Bool
        let messageID: String?
    }

    private var jumpButton: some View {
        Button {
            model.showLatest(in: chat.id)
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "arrow.down")
                if model.isViewingHistory { Text("Vai ai più recenti") }
            }
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 10)
            .frame(minWidth: 32, minHeight: 32)
            .background(Theme.list, in: Capsule())
            .overlay(Capsule().strokeBorder(Theme.frame, lineWidth: 1))
        }
        .buttonStyle(.plain)
        .help("Vai ai messaggi più recenti")
        .accessibilityLabel("Vai ai messaggi più recenti")
        .padding(14)
    }

    @ViewBuilder
    private var quoteNavigationStatus: some View {
        if model.loadingQuotedMessage {
            HStack(spacing: 7) {
                ProgressView().controlSize(.small)
                Text("Caricamento del messaggio originale…")
            }
            .font(.system(size: 12))
            .foregroundStyle(Theme.secondary)
            .padding(.horizontal, 26)
            .frame(maxWidth: 850, alignment: .leading)
        } else if let notice = model.quoteNavigationNotice {
            Label(notice, systemImage: "info.circle")
                .font(.system(size: 12))
                .foregroundStyle(Theme.secondary)
                .padding(.horizontal, 26)
                .frame(maxWidth: 850, alignment: .leading)
        }
    }

    @ViewBuilder
    private var reactionStatus: some View {
        if let error = model.reactionError {
            HStack(spacing: 8) {
                Label(error, systemImage: "exclamationmark.circle")
                    .frame(maxWidth: .infinity, alignment: .leading)
                Button {
                    model.reactionError = nil
                } label: {
                    Image(systemName: "xmark")
                        .frame(width: 26, height: 26)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("Chiudi l’avviso sulle reazioni")
                .accessibilityLabel("Chiudi l’avviso sulle reazioni")
            }
            .font(.system(size: 12))
            .foregroundStyle(Theme.warning)
            .padding(.horizontal, 10)
            .padding(.vertical, 3)
            .background(Theme.list, in: RoundedRectangle(cornerRadius: 9))
            .padding(.horizontal, 26)
            .frame(maxWidth: 850)
            .frame(maxWidth: .infinity)
        }
    }

    private func reactionPicker(for messageID: String) -> Binding<Bool> {
        Binding(get: { reactionPickerMessageID == messageID }, set: { presented in
            if presented {
                composerEmoji.dismiss()
                composerFocused = false
                reactionPickerMessageID = messageID
            } else if reactionPickerMessageID == messageID {
                reactionPickerMessageID = nil
            }
        })
    }

    private func dateDivider(_ time: Int64) -> some View {
        HStack(spacing: 11) {
            Rectangle().fill(Theme.frame).frame(height: 1).accessibilityHidden(true)
            Text(ChatTime.day(time))
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(Theme.secondary)
                .accessibilityAddTraits(.isHeader)
            Rectangle().fill(Theme.frame).frame(height: 1).accessibilityHidden(true)
        }
        .padding(.top, 13)
        .padding(.bottom, 5)
    }

    private var composer: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let edit {
                composerBanner(title: "Modifica messaggio", preview: edit.original, symbol: "pencil",
                               cancelLabel: "Annulla modifica", busy: edit.saving) {
                    model.cancelEdit(in: chat.id, token: edit.token)
                }
            } else if let reply {
                composerBanner(title: replyTitle(reply.quote), preview: reply.quote.preview, symbol: "arrowshape.turn.up.left",
                               cancelLabel: "Annulla risposta", busy: submitting) {
                    model.cancelReply(in: chat.id, token: reply.token)
                    focusComposer(editToken: nil)
                }
            }
            if let attachment, edit == nil {
                AttachmentDraftView(draft: attachment, sending: submitting, provider: chat.provider,
                                    hasCaption: !draft.wrappedValue.isEmpty) {
                    model.attach(nil, in: chat.id)
                    focusComposer(editToken: nil)
                }
            }
            let sendError = model.sendError ?? (model.messages.isEmpty ? nil : model.threadError)
            if let error = edit == nil ? sendError : edit?.error {
                Label(error, systemImage: "exclamationmark.circle")
                    .font(.system(size: 12))
                    .foregroundStyle(Theme.warning)
            }
            if let typing = chat.typingStatus, model.connectionError == nil {
                Label(typing, systemImage: "ellipsis.bubble")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.accent)
                    .lineLimit(1)
                    .padding(.leading, 7)
            }
            HStack(alignment: .bottom, spacing: 4) {
                if edit == nil {
                    AttachButton(onPick: attach).disabled(submitting)
                }
                EmojiPickerButton(emoji: composerEmoji) { composerFocused = true }
                    .disabled(edit?.saving == true)
                TextField(edit != nil ? "Modifica il messaggio…" : (attachment == nil ? "Scrivi un messaggio…" : "Aggiungi una didascalia…"),
                          text: composerText, axis: .vertical)
                    .textFieldStyle(.plain)
                    .font(.system(size: 14))
                    .lineLimit(1...4)
                    .padding(.leading, 7)
                    .padding(.vertical, 9)
                    .focused($composerFocused)
                    .disabled(edit?.saving == true)
                    .onKeyPress(.return, phases: .down) { press in
                        if !press.modifiers.isDisjoint(with: [.shift, .option, .control]) { return .ignored }
                        if composerEmoji.acceptSelection() { return .handled }
                        submit()
                        return .handled
                    }
                    .id(edit?.token)
                Button(action: submit) {
                    if submitting {
                        ProgressView().controlSize(.small)
                            .frame(width: 35, height: 35)
                    } else {
                        Image(systemName: edit == nil ? "arrow.up" : "checkmark")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(canSubmit ? Theme.onAccent : Theme.secondary)
                            .frame(width: 35, height: 35)
                            .background(canSubmit ? Theme.accent : Theme.selection,
                                        in: RoundedRectangle(cornerRadius: 10))
                    }
                }
                .buttonStyle(.plain)
                .disabled(!canSubmit)
                .help(edit == nil ? "Invia (Invio)" : "Salva modifica (Invio)")
                .accessibilityLabel(composerActionLabel)
            }
            .padding(7)
            .background(Theme.input, in: RoundedRectangle(cornerRadius: 14))
            .overlay {
                RoundedRectangle(cornerRadius: 14)
                    .strokeBorder(composerFocused ? Theme.accent : Theme.frame, lineWidth: 1)
                    .allowsHitTesting(false)
            }
            .overlay(alignment: .topLeading) {
                EmojiSuggestionList(emoji: composerEmoji)
                    .fixedSize()
                    .alignmentGuide(.top) { $0[.bottom] + 8 }
            }
        }
        .padding(.horizontal, 25)
        .padding(.top, 10)
        .padding(.bottom, 18)
        .frame(maxWidth: 850)
        .frame(maxWidth: .infinity)
    }

    private var composerActionLabel: String {
        if edit != nil { return submitting ? "Salvataggio in corso" : "Salva modifica" }
        return submitting ? "Invio in corso" : "Invia messaggio"
    }

    private func replyTitle(_ quote: MessageQuote) -> String {
        switch quote.sender {
        case "": return "Rispondi al messaggio"
        case "Tu": return "Rispondi al tuo messaggio"
        default: return "Rispondi a \(quote.sender)"
        }
    }

    private func composerBanner(title: String, preview: String, symbol: String,
                                cancelLabel: String, busy: Bool, onCancel: @escaping () -> Void) -> some View {
        HStack(spacing: 9) {
            Image(systemName: symbol)
                .foregroundStyle(Theme.accent)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 3) {
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
                    .lineLimit(1)
                Text(preview)
                    .font(.system(size: 11))
                    .foregroundStyle(Theme.secondary)
                    .lineLimit(1)
            }
            Spacer(minLength: 0)
            Button(action: onCancel) {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .medium))
                    .frame(width: 26, height: 26)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(busy)
            .accessibilityLabel(cancelLabel)
            .help(cancelLabel)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(Theme.selection, in: RoundedRectangle(cornerRadius: 9))
    }

    private func editLatest() -> Bool {
        guard model.selection == chat.id, model.edits[chat.id] == nil, model.accountSheet == nil,
              !model.isViewingHistory, attachment == nil,
              model.drafts[chat.id, default: ""].isEmpty,
              let message = model.messages.last(where: \.isEditableText) else { return false }
        return model.beginEdit(message.id, in: chat.id)
    }

    private func editMessage(_ messageID: String) {
        if model.beginEdit(messageID, in: chat.id) {
            focusComposer(editToken: model.edits[chat.id]?.token)
        }
    }

    private func replyToMessage(_ messageID: String) {
        if model.beginReply(messageID, in: chat.id) {
            focusComposer(editToken: nil)
        }
    }

    private func openQuote(_ messageID: String) {
        Task { await model.openQuotedMessage(messageID, in: chat.id) }
    }

    private func focusComposer(editToken: UUID?) {
        Task {
            await Task.yield()
            if model.selection == chat.id, model.edits[chat.id]?.token == editToken, model.accountSheet == nil {
                composerFocused = true
            }
        }
    }

    private func attach(_ url: URL) {
        model.attach(url, in: chat.id)
        focusComposer(editToken: nil)
    }

    private func submit() {
        guard canSubmit else { return }
        if let edit {
            Task { await model.saveEdit(in: chat.id, token: edit.token) }
        } else {
            model.send(to: chat.id)
        }
    }

    private func scrollToLatest(using proxy: ScrollViewProxy) {
        withAnimation(reduceMotion ? nil : .easeOut(duration: 0.18)) {
            proxy.scrollTo(InboxModel.ThreadScrollTarget.latest, anchor: .bottom)
        }
    }

    private func applyThreadScrollRequest(using proxy: ScrollViewProxy) async {
        guard let request = model.threadScrollRequest else {
            highlightedMessageID = nil
            return
        }
        await Task.yield()
        guard !Task.isCancelled, model.selection == chat.id, model.threadScrollRequest == request else { return }
        switch request.target {
        case .latest:
            highlightedMessageID = nil
            scrollToLatest(using: proxy)
        case let .message(id):
            highlightedMessageID = id
            withAnimation(reduceMotion ? nil : .easeOut(duration: 0.22)) {
                proxy.scrollTo(request.target, anchor: .center)
            }
            do { try await Task.sleep(for: .seconds(2.5)) } catch { return }
            if !Task.isCancelled, model.threadScrollRequest == request {
                highlightedMessageID = nil
            }
        }
    }
}

private struct MessageBubble: View {
    let message: Message
    let chat: ChatKey
    let model: InboxModel
    let grouped: Bool
    let viewportHeight: CGFloat
    @State private var avatarIsVisible = false
    @State private var reactionActionHovered = false
    @FocusState private var reactionActionFocused: Bool
    let highlighted: Bool
    let editEnabled: Bool
    let replyEnabled: Bool
    @Binding var reactionPickerPresented: Bool
    let onEdit: () -> Void
    let onReply: () -> Void
    let onResendSticker: () -> Void
    let onOpenQuote: (String) -> Void
    let preview: (URL) -> Void

    private var reactEnabled: Bool {
        model.connectionError == nil && !model.isReacting(to: message.id, in: chat)
    }

    private var avatarPeer: ChatKey? {
        if chat.provider == .discord { return chat }
        guard let avatarID = message.avatarID, !avatarID.isEmpty else { return nil }
        return ChatKey(provider: chat.provider, rawID: avatarID)
    }

    var body: some View {
        HStack(alignment: .messageBubbleBottom, spacing: 8) {
            if message.outgoing {
                Spacer(minLength: 43)
            } else if grouped {
                Color.clear.frame(width: 25, height: 1).accessibilityHidden(true)
            } else if let peer = avatarPeer {
                // Only ask the engine for photos next to visible bubbles.
                ZStack {
                    if avatarIsVisible {
                        PeerAvatar(peer: peer, name: displaySender, size: 25, model: model)
                    }
                }
                .frame(width: 25, height: 25)
                .onGeometryChange(for: Bool.self) { geometry in
                    let frame = geometry.frame(in: .named("thread-viewport"))
                    return frame.maxY >= 0 && frame.minY <= viewportHeight
                } action: { avatarIsVisible = $0 }
            } else {
                Avatar(name: displaySender, size: 25)
            }
            VStack(alignment: message.outgoing ? .trailing : .leading, spacing: 4) {
                HStack(spacing: 4) {
                    if message.outgoing { reactionAction }
                    bubble
                    if !message.outgoing { reactionAction }
                }
                .contentShape(Rectangle())
                .onHover { reactionActionHovered = $0 }
                .alignmentGuide(.messageBubbleBottom) { $0[.bottom] }
                if !message.reactions.isEmpty {
                    MessageReactionChips(reactions: message.reactions, outgoing: message.outgoing,
                                         maxWidth: BubbleWidth.limit, action: react)
                        .disabled(!reactEnabled)
                }
                if let receipt = message.receiptLabel {
                    Text(receipt)
                        .font(.system(size: 11, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(Theme.secondary)
                        .padding(.trailing, 4)
                }
            }
            if !message.outgoing { Spacer(minLength: 43) }
        }
        .onDisappear {
            if reactionPickerPresented { reactionPickerPresented = false }
        }
    }

    private var reactionAction: some View {
        let visible = reactionActionHovered || reactionActionFocused || reactionPickerPresented
        let label = "Aggiungi reazione"
        return Button {
            reactionPickerPresented.toggle()
        } label: {
            Image(systemName: "face.smiling")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(reactionPickerPresented ? Theme.accent : Theme.secondary)
                .frame(width: 28, height: 28)
                .background(reactionPickerPresented ? Theme.selection : Theme.list, in: Circle())
                .overlay(Circle().strokeBorder(Theme.frame, lineWidth: 1))
                .opacity(visible ? 1 : 0)
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .focused($reactionActionFocused)
        .allowsHitTesting(visible)
        .disabled(!reactEnabled)
        .help(label)
        .accessibilityLabel(label)
        .accessibilityIdentifier("reaction-picker-\(message.id)")
        .popover(isPresented: $reactionPickerPresented, arrowEdge: .top) {
            MessageReactionPicker(
                selected: Set(message.reactions.filter(\.mine).map(\.emoji)),
                onChoose: react
            )
            .onExitCommand { reactionPickerPresented = false }
        }
    }

    private var bubble: some View {
        BubbleWidth {
            VStack(alignment: message.outgoing ? .trailing : .leading, spacing: 3) {
                if !grouped && !message.outgoing && !message.sender.isEmpty {
                    Text(displaySender)
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(Theme.accent)
                        .lineLimit(1)
                        .accessibilityHidden(true)
                        .allowsHitTesting(false)
                }
                if let quote = message.replyTo {
                    Button { onOpenQuote(quote.id) } label: { quotation(quote) }
                        .buttonStyle(.plain)
                        .help("Vai al messaggio originale")
                        .accessibilityLabel(quote.sender.isEmpty
                            ? "Vai al messaggio originale" : "Vai al messaggio originale di \(quote.sender)")
                        .accessibilityValue(quote.preview)
                }
                if let media = message.media {
                    MediaBubble(chat: chat, messageID: message.id, media: media, transfer: model.mediaTransfer,
                                viewportHeight: viewportHeight, preview: preview)
                        .id(media)
                }
                if let unsupported = message.unsupported {
                    unsupportedContent(unsupported)
                }
                if !message.text.isEmpty {
                    MessageText(text: message.text, viewportHeight: viewportHeight, actions: messageActions, reply: reply)
                        .accessibilityLabel(Text(message.unsupported == nil
                            ? [displaySender, message.text, timeLabel].filter { !$0.isEmpty }.joined(separator: ", ")
                            : message.text))
                }
                if !timeLabel.isEmpty {
                    Text(timeLabel)
                        .font(.system(size: 10))
                        .monospacedDigit()
                        .foregroundStyle(Theme.secondary)
                        .accessibilityHidden(true)
                        .allowsHitTesting(false)
                }
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 7)
            .background {
                RoundedRectangle(cornerRadius: 12)
                    .fill(message.outgoing ? Theme.outgoing : Theme.incoming)
                    .onTapGesture(count: 2, perform: reply)
            }
            .overlay {
                if highlighted {
                    RoundedRectangle(cornerRadius: 12)
                        .strokeBorder(Theme.accent, lineWidth: 2)
                        .allowsHitTesting(false)
                        .accessibilityHidden(true)
                }
            }
        }
        .contentShape(RoundedRectangle(cornerRadius: 12))
        .contextMenu {
            ForEach(messageActions) { action in
                Button(action.title, systemImage: action.symbol, action: action.perform)
                    .disabled(!action.enabled)
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityActions {
            Button("Aggiungi reazione") { reactionPickerPresented = true }
                .disabled(!reactEnabled)
            if chat.provider == .discord, message.media?.kind == .sticker {
                Button("Invia di nuovo lo sticker", action: onResendSticker)
                    .disabled(!model.canResendSticker(message.id, in: chat))
            }
        }
    }

    private var messageActions: [MessageAction] {
        var actions = [MessageAction("Aggiungi reazione", "face.smiling", enabled: reactEnabled) {
            reactionPickerPresented = true
        }]
        actions.append(MessageAction("Rispondi", "arrowshape.turn.up.left", enabled: replyEnabled, perform: onReply))
        if chat.provider == .discord, message.media?.kind == .sticker {
            actions.append(MessageAction("Invia di nuovo lo sticker", "paperplane",
                                         enabled: model.canResendSticker(message.id, in: chat),
                                         perform: onResendSticker))
        }
        if !message.text.isEmpty {
            actions.append(MessageAction("Copia", "doc.on.doc") { copy(message.text) })
        }
        if message.unsupported != nil {
            actions.append(MessageAction("Copia ID messaggio", "doc.on.doc") { copy(message.id) })
        }
        if message.isEditableText {
            actions.append(MessageAction("Modifica", "pencil", enabled: editEnabled, perform: onEdit))
        }
        return actions
    }

    private func unsupportedContent(_ unsupported: UnsupportedMessage) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Label(UnsupportedMessage.title, systemImage: "exclamationmark.bubble")
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(Theme.primary)
                .fixedSize(horizontal: false, vertical: true)
                .onTapGesture(count: 2, perform: reply)
            Text(message.id)
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(Theme.secondary)
                .fixedSize(horizontal: false, vertical: true)
                .textSelection(.enabled)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
        .background(Theme.paper.opacity(0.65), in: RoundedRectangle(cornerRadius: 6))
        .help("Tipo: \(unsupported.kind)")
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text([displaySender, UnsupportedMessage.title, timeLabel]
            .filter { !$0.isEmpty }.joined(separator: ", ")))
        .accessibilityValue(Text("ID \(message.id), tipo \(unsupported.kind)"))
        .accessibilityAction(named: Text("Copia ID messaggio")) { copy(message.id) }
    }

    private func quotation(_ quote: MessageQuote) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(quote.sender.isEmpty ? "Messaggio citato" : quote.sender)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Theme.accent)
                .lineLimit(1)
            Text(quote.preview)
                .font(.system(size: 12))
                .foregroundStyle(Theme.secondary)
                .lineLimit(2)
        }
        .padding(.leading, 8)
        .padding(.trailing, 7)
        .padding(.vertical, 5)
        .background(Theme.paper.opacity(0.55), in: RoundedRectangle(cornerRadius: 5))
        .contentShape(Rectangle())
        .overlay(alignment: .leading) {
            Capsule().fill(Theme.accent).frame(width: 2)
        }
    }

    private func reply() {
        if replyEnabled { onReply() }
    }

    private func react(_ emoji: String) {
        guard reactEnabled else { return }
        reactionPickerPresented = false
        Task { await model.toggleReaction(emoji, messageID: message.id, in: chat) }
    }

    private func copy(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }

    private var timeLabel: String {
        let time = ChatTime.clock(message.time)
        guard message.edited == true else { return time }
        return time.isEmpty ? "modificato" : "modificato · \(time)"
    }

    private var displaySender: String {
        if message.outgoing { return "Tu" }
        return message.sender.isEmpty ? "Mittente" : message.sender
    }
}

private extension VerticalAlignment {
    private enum MessageBubbleBottom: AlignmentID {
        static func defaultValue(in dimensions: ViewDimensions) -> CGFloat { dimensions[.bottom] }
    }

    static let messageBubbleBottom = VerticalAlignment(MessageBubbleBottom.self)
}

private struct BubbleWidth: Layout {
    static let limit: CGFloat = 470

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        guard let bubble = subviews.first else { return .zero }
        let natural = bubble.sizeThatFits(.unspecified)
        let width = min(natural.width, proposal.width ?? Self.limit, Self.limit)
        return bubble.sizeThatFits(ProposedViewSize(width: width, height: nil))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews.first?.place(at: bounds.origin, anchor: .topLeading, proposal: ProposedViewSize(bounds.size))
    }
}
