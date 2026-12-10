import AppKit
import Foundation
import Observation

@MainActor
@Observable
final class InboxModel {
    struct MessageEdit {
        let token = UUID()
        let messageID: String
        let original: String
        var text: String
        var saving = false
        var error: String?

        var canSave: Bool {
            !saving && text != original && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        }
    }

    struct MessageReply {
        let token = UUID()
        let quote: MessageQuote
    }

    enum ChatPreferenceChange {
        case pinned(Bool)
        case mutedUntil(Int64)
    }

    enum ThreadScrollTarget: Hashable {
        case message(String)
        case latest
    }

    struct ThreadScrollRequest: Equatable {
        let id = UUID()
        let target: ThreadScrollTarget
    }

    private(set) var snapshot: Snapshot? {
        didSet {
            let unread = snapshot?.unreadCount ?? 0
            if unread != (oldValue?.unreadCount ?? 0) { onUnreadCountChange?(unread) }
        }
    }
    private(set) var selection: ChatKey?
    private var recentMessages: [Message] = []
    private var historicalMessages: [Message]?
    private var historicalAnchor: String?
    var messages: [Message] { historicalMessages ?? recentMessages }
    var isViewingHistory: Bool { historicalMessages != nil }
    private(set) var loadingQuotedMessage = false
    private(set) var quoteNavigationNotice: String?
    private(set) var threadScrollRequest: ThreadScrollRequest?
    private(set) var recentPageID = UUID()
    private(set) var loadingMessages = false
    private(set) var hasOpenedSelection = false
    private(set) var isForeground = false
    private(set) var connectionError: String?
    var chatPreferenceError: String?
    private(set) var updatingChatPreferences: Set<ChatKey> = []
    private(set) var threadError: String?
    var reactionError: String?
    private var reacting: Set<ReactionTarget> = []
    private var sendErrors: [ChatKey: String] = [:]
    var sendError: String? { selection.flatMap { sendErrors[$0] } }
    private(set) var sending: Set<ChatKey> = []
    private(set) var edits: [ChatKey: MessageEdit] = [:]
    private(set) var replies: [ChatKey: MessageReply] = [:]
    private(set) var accountError: String?
    private(set) var submittingAccount = false
    private(set) var providerFilter: Provider?
    var unreadOnly = false
    var accountSheet: Provider?
    var drafts: [ChatKey: String] = [:]
    private(set) var attachments: [ChatKey: MediaDraft] = [:]

    @ObservationIgnored private let bridge: EngineBridge
    @ObservationIgnored var onUnreadCountChange: ((Int) -> Void)?
    @ObservationIgnored private var notificationTarget: ChatKey?
    @ObservationIgnored let avatars: AvatarLoader
    @ObservationIgnored let mediaTransfer: MediaTransfer
    @ObservationIgnored private var started = false
    @ObservationIgnored private var refreshing = false
    @ObservationIgnored private var queuedRefresh = false
    @ObservationIgnored private var queuedReloadSelected = false
    @ObservationIgnored private var chatPreferencesAwaitingSnapshot: Set<ChatKey> = []
    @ObservationIgnored private var eventRefresh: Task<Void, Never>?
    @ObservationIgnored private var reconnect: Task<Void, Never>?
    @ObservationIgnored private var retryDelay = 1
    @ObservationIgnored private var threadRevision = UUID()
    @ObservationIgnored private var threadReload: Task<Void, Never>?
    @ObservationIgnored private var quoteRevision = UUID()
    @ObservationIgnored private var dismissQuoteNotice: Task<Void, Never>?
    @ObservationIgnored private var markingRead: Set<ChatKey> = []
    @ObservationIgnored private var readBackoff: [ChatKey: ReadBackoff] = [:]
    @ObservationIgnored private var typingChat: ChatKey?
    @ObservationIgnored private var lastTypingPulse: ContinuousClock.Instant?
    @ObservationIgnored private var typingRefresh: Task<Void, Never>?
    @ObservationIgnored private var typingIdle: Task<Void, Never>?

    private struct ReadBackoff {
        let delay: Duration
        let retryAt: ContinuousClock.Instant
    }

    private struct ReactionTarget: Hashable {
        let chat: ChatKey
        let messageID: String
    }

    convenience init() {
        self.init(bridge: EngineBridge())
    }

    init(bridge: EngineBridge) {
        self.bridge = bridge
        avatars = AvatarLoader(bridge: bridge)
        mediaTransfer = MediaTransfer(bridge: bridge)
    }

    var chats: [Chat] {
        (snapshot?.chats ?? []).filter { chat in
            !chat.isPinned && (providerFilter == nil || chat.provider == providerFilter)
                && (!unreadOnly || chat.unread > 0)
        }
    }

    var pinnedChats: [Chat] { (snapshot?.chats ?? []).filter(\.isPinned) }

    var availableProviders: [Provider] {
        snapshot?.mode == .live ? Provider.allCases : [.whatsapp, .telegram]
    }

    func nextMuteExpiration(after now: Date) -> Date? {
        snapshot?.chats.lazy.compactMap { $0.muteExpiration(after: now) }.min()
    }

    var selectedChat: Chat? { snapshot?.chats.first { $0.id == selection } }

    func account(_ provider: Provider) -> Account? {
        snapshot?.accounts.first { $0.provider == provider }
    }

    func start() {
        guard !started else { return }
        started = true
        bridge.onChange = { [weak self] in self?.coalesceRefresh() }
        bridge.onDisconnect = { [weak self] error in
            self?.connectionError = error.localizedDescription
            self?.stopTyping()
            self?.scheduleReconnect()
        }
        requestRefresh()
    }

    func quit() {
        setForeground(false)
        reconnect?.cancel()
        eventRefresh?.cancel()
        bridge.stopEngine()
    }

    func requestRefresh(reloadSelected: Bool = true) {
        reconnect?.cancel()
        reconnect = nil
        guard !refreshing else {
            queuedRefresh = true
            queuedReloadSelected = queuedReloadSelected || reloadSelected
            return
        }
        refreshing = true
        Task { await refresh(reloadSelected: reloadSelected) }
    }

    func filter(by provider: Provider?) {
        providerFilter = provider
        if let provider, let chat = selectedChat, chat.provider != provider, !chat.isPinned {
            select(nil)
        }
    }

    func updateChatPreference(_ change: ChatPreferenceChange, in chat: ChatKey) async {
        guard updatingChatPreferences.insert(chat).inserted else { return }
        do {
            switch change {
            case let .pinned(active):
                _ = try await bridge.request("setPinned", chat: chat, active: active, as: EmptyResult.self)
            case let .mutedUntil(until):
                _ = try await bridge.request("setMute", chat: chat, mutedUntil: until, as: EmptyResult.self)
            }
            // Keep the menu disabled until a snapshot requested after this acknowledgment arrives.
            chatPreferencesAwaitingSnapshot.insert(chat)
            requestRefresh(reloadSelected: false)
        } catch {
            updatingChatPreferences.remove(chat)
            chatPreferenceError = error.localizedDescription
        }
    }

    func select(_ chat: Chat?, userInitiated: Bool = false) {
        if userInitiated { notificationTarget = nil }
        let key = chat?.id
        if selection != key {
            stopTyping()
            hasOpenedSelection = userInitiated
            threadRevision = UUID()
            threadReload = nil
            selection = key
            recentMessages = []
            resetQuoteNavigation()
            threadError = nil
            reactionError = nil
            loadingMessages = key != nil
            if key != nil { reloadThread() }
        }
        if userInitiated { hasOpenedSelection = true }
    }

    // A non-nil delay requests another local IPC attempt while this horizon is still visible.
    func markVisibleChatRead(_ chat: ChatKey, throughID: String) async -> Duration? {
        guard selection == chat, isForeground, accountSheet == nil, hasOpenedSelection,
              connectionError == nil, !loadingMessages, !loadingQuotedMessage, !isViewingHistory,
              recentMessages.last?.id == throughID else { return nil }

        let now = ContinuousClock.now
        if let retryAt = readBackoff[chat]?.retryAt, retryAt > now {
            return now.duration(to: retryAt)
        }
        guard markingRead.insert(chat).inserted else { return .seconds(1) }
        defer { markingRead.remove(chat) }

        do {
            _ = try await bridge.request("read", chat: chat, throughID: throughID, as: EmptyResult.self)
            readBackoff[chat] = nil
            coalesceRefresh()
            return nil
        } catch {
            let delay = min((readBackoff[chat]?.delay ?? .milliseconds(500)) * 2, .seconds(15))
            readBackoff[chat] = ReadBackoff(delay: delay, retryAt: .now.advanced(by: delay))
            return delay
        }
    }

    func setForeground(_ active: Bool) {
        guard active != isForeground else { return }
        isForeground = active
        if !active { stopTyping() }
        if snapshot != nil, connectionError == nil { bridge.setForeground(active) }
    }

    func composerEdited(_ chat: ChatKey) {
        guard chat.provider.sendsTyping, selection == chat, isForeground, accountSheet == nil, connectionError == nil,
              account(chat.provider)?.state == "ready", !sending.contains(chat) else { return }
        if typingChat != chat {
            stopTyping()
            typingChat = chat
        }

        let now = ContinuousClock.now
        if let nextPulse = lastTypingPulse?.advanced(by: .seconds(3)), now < nextPulse {
            if typingRefresh == nil {
                typingRefresh = Task { [weak self] in
                    do { try await Task.sleep(until: nextPulse, clock: .continuous) } catch { return }
                    guard !Task.isCancelled, let self else { return }
                    self.typingRefresh = nil
                    self.pulseTyping(chat)
                }
            }
        } else {
            pulseTyping(chat)
        }

        typingIdle?.cancel()
        if typingChat == chat {
            typingIdle = Task { [weak self] in
                do { try await Task.sleep(for: .seconds(4)) } catch { return }
                if !Task.isCancelled { self?.stopTyping(for: chat) }
            }
        }
    }

    func stopTyping(for chat: ChatKey? = nil) {
        guard let typingChat, chat == nil || chat == typingChat else { return }
        self.typingChat = nil
        lastTypingPulse = nil
        typingRefresh?.cancel()
        typingRefresh = nil
        typingIdle?.cancel()
        typingIdle = nil
        bridge.setTyping(false, chat: typingChat)
    }

    private func pulseTyping(_ chat: ChatKey) {
        guard typingChat == chat else { return }
        lastTypingPulse = .now
        bridge.setTyping(true, chat: chat)
    }

    func reloadThread() {
        guard let selection else { return }
        let revision = UUID()
        threadRevision = revision
        loadingMessages = true
        threadReload = Task {
            defer {
                if threadRevision == revision { threadReload = nil }
            }
            do {
                let latest = try await bridge.request("messages", chat: selection, as: [Message].self)
                guard threadRevision == revision else { return }
                recentMessages = latest
                threadError = nil
                loadingMessages = false
                await refreshHistoricalMessages(in: selection, using: latest, threadRevision: revision)
            } catch {
                guard threadRevision == revision else { return }
                threadError = error.localizedDescription
                loadingMessages = false
            }
        }
    }

    private func refreshHistoricalMessages(in chat: ChatKey, using recent: [Message], threadRevision: UUID) async {
        guard let historicalAnchor, let historicalMessages else { return }
        mergeHistoricalMessages(recent)
        let recentIDs = Set(recent.map(\.id))
        guard historicalMessages.contains(where: { !recentIDs.contains($0.id) }) else { return }
        let revision = quoteRevision
        let page = try? await bridge.request("messages", chat: chat, messageID: historicalAnchor, as: [Message].self)
        guard let page, self.threadRevision == threadRevision, quoteRevision == revision else { return }
        mergeHistoricalMessages(page)
    }

    // Keep the pinned page's identities and order, even when newer messages move the receipt markers.
    private func mergeHistoricalMessages(_ updated: [Message]) {
        let byID = Dictionary(updated.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        let hasSentMarker = updated.contains { $0.lastSent == true }
        let hasReadMarker = updated.contains { $0.lastReadAt != nil }
        historicalMessages = historicalMessages?.map { message in
            if let current = byID[message.id] { return current }
            var message = message
            if hasSentMarker { message.lastSent = nil }
            if hasReadMarker { message.lastReadAt = nil }
            return message
        }
    }

    func isReacting(to messageID: String, in chat: ChatKey) -> Bool {
        reacting.contains(ReactionTarget(chat: chat, messageID: messageID))
    }

    func toggleReaction(_ emoji: String, messageID: String, in chat: ChatKey) async {
        guard selection == chat, connectionError == nil, !emoji.isEmpty,
              let message = messages.first(where: { $0.id == messageID }) else { return }
        let target = ReactionTarget(chat: chat, messageID: messageID)
        guard reacting.insert(target).inserted else { return }
        defer { reacting.remove(target) }

        reactionError = nil
        // The engine uses fully qualified emoji. Match presentation variants when toggling.
        let choice = emoji.replacingOccurrences(of: "\u{FE0F}", with: "")
        let mine = message.reactions.first {
            $0.mine && $0.emoji.replacingOccurrences(of: "\u{FE0F}", with: "") == choice
        }
        let isDiscord = chat.provider == .discord
        do {
            _ = try await bridge.request("react", chat: chat, messageID: messageID,
                                         emoji: isDiscord ? (mine?.emoji ?? emoji) : (mine == nil ? emoji : ""),
                                         removeReaction: isDiscord ? mine != nil : nil, as: EmptyResult.self)
            guard selection == chat else { return }
            reloadThread()
            // A refresh from a concurrent change can supersede this request.
            while selection == chat, let reload = threadReload { await reload.value }
        } catch {
            guard selection == chat else { return }
            switch error {
            case EngineBridge.Failure.stopped, EngineBridge.Failure.timeout:
                reactionError = "Esito incerto. Controlla se la reazione è stata applicata prima di riprovare."
            default:
                reactionError = error.localizedDescription
            }
        }
    }

    func openQuotedMessage(_ messageID: String, in chat: ChatKey) async {
        guard selection == chat else { return }
        let revision = UUID()
        quoteRevision = revision
        clearQuoteNotice()
        loadingQuotedMessage = false
        guard !messageID.isEmpty else {
            showQuoteNotice("Messaggio originale non disponibile.")
            return
        }
        if messages.contains(where: { $0.id == messageID }) {
            if historicalAnchor == nil { historicalAnchor = messageID }
            historicalMessages = messages
            threadScrollRequest = ThreadScrollRequest(target: .message(messageID))
            return
        }
        if recentMessages.contains(where: { $0.id == messageID }) {
            historicalAnchor = messageID
            historicalMessages = recentMessages
            threadScrollRequest = ThreadScrollRequest(target: .message(messageID))
            return
        }

        loadingQuotedMessage = true
        defer { if quoteRevision == revision { loadingQuotedMessage = false } }
        do {
            let page = try await bridge.request("messages", chat: chat, messageID: messageID, as: [Message].self)
            guard quoteRevision == revision, !Task.isCancelled else { return }
            guard page.contains(where: { $0.id == messageID }) else {
                showQuoteNotice("Messaggio originale non disponibile.")
                return
            }
            historicalAnchor = messageID
            historicalMessages = page
            threadScrollRequest = ThreadScrollRequest(target: .message(messageID))
        } catch {
            guard quoteRevision == revision, !Task.isCancelled else { return }
            switch error {
            case EngineBridge.Failure.rejected:
                showQuoteNotice("Messaggio originale non disponibile.")
            default:
                showQuoteNotice("Non è stato possibile aprire il messaggio originale.")
            }
        }
    }

    func showLatest(in chat: ChatKey) {
        guard selection == chat else { return }
        let wasViewingHistory = isViewingHistory
        resetQuoteNavigation()
        threadScrollRequest = ThreadScrollRequest(target: .latest)
        if wasViewingHistory {
            // Discard the historical page's scroll offset before laying out the recent rows.
            recentPageID = UUID()
            reloadThread()
        }
    }

    private func resetQuoteNavigation() {
        quoteRevision = UUID()
        historicalMessages = nil
        historicalAnchor = nil
        loadingQuotedMessage = false
        threadScrollRequest = nil
        clearQuoteNotice()
    }

    private func showQuoteNotice(_ notice: String) {
        quoteNavigationNotice = notice
        dismissQuoteNotice = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(4)) } catch { return }
            if !Task.isCancelled { self?.quoteNavigationNotice = nil }
        }
    }

    private func clearQuoteNotice() {
        dismissQuoteNotice?.cancel()
        dismissQuoteNotice = nil
        quoteNavigationNotice = nil
    }

    func attach(_ url: URL?, in chat: ChatKey) {
        guard canAttach(in: chat) else { return }
        do {
            attachments[chat] = try url.map { try MediaDraft(url: $0) }
            sendErrors[chat] = nil
        } catch {
            sendErrors[chat] = error.localizedDescription
        }
    }

    func attachPastedImage(from items: @autoclosure () -> [NSPasteboardItem]?, in chat: ChatKey) -> Bool {
        guard canAttach(in: chat), accountSheet == nil else { return false }
        do {
            guard let draft = try ComposerImagePaste.draft(from: items()) else { return false }
            attachments[chat] = draft
            sendErrors[chat] = nil
        } catch {
            sendErrors[chat] = error.localizedDescription
        }
        return true
    }

    private func canAttach(in chat: ChatKey) -> Bool {
        selection == chat && edits[chat] == nil && !sending.contains(chat)
    }

    private func canSend(in chat: ChatKey) -> Bool {
        canAttach(in: chat) && connectionError == nil
    }

    func canResendSticker(_ messageID: String, in chat: ChatKey) -> Bool {
        chat.provider == .discord && canSend(in: chat) && accountSheet == nil
            && messages.contains { $0.id == messageID && $0.media?.kind == .sticker }
    }

    func resendSticker(_ messageID: String, in chat: ChatKey) {
        guard canResendSticker(messageID, in: chat) else { return }
        sendMessage(to: chat) {
            _ = try await self.bridge.request("sendSticker", chat: chat, messageID: messageID,
                                              as: EmptyResult.self)
        }
    }

    func send(to chat: ChatKey) {
        let draft = drafts[chat] ?? ""
        let attachment = attachments[chat]
        guard canSend(in: chat),
              attachment != nil || !draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        let reply = replies[chat]
        sendMessage(to: chat) {
            if let attachment {
                try await self.mediaTransfer.send(attachment, caption: draft, chat: chat, replyTo: reply?.quote.id)
                if self.attachments[chat]?.id == attachment.id { self.attachments[chat] = nil }
            } else {
                _ = try await self.bridge.request("send", chat: chat, text: draft, replyToID: reply?.quote.id,
                                                  as: EmptyResult.self)
            }
            if self.drafts[chat] == draft { self.drafts[chat] = nil }
            if self.replies[chat]?.token == reply?.token { self.replies[chat] = nil }
        }
    }

    private func sendMessage(to chat: ChatKey, perform: @escaping () async throws -> Void) {
        let pageAtSend = quoteRevision
        stopTyping(for: chat)
        sending.insert(chat)
        sendErrors[chat] = nil
        Task {
            defer { sending.remove(chat) }
            do {
                try await perform()
                if selection == chat {
                    if isViewingHistory && pageAtSend == quoteRevision {
                        showLatest(in: chat)
                    } else {
                        reloadThread()
                    }
                }
                coalesceRefresh()
            } catch {
                if let failure = error as? EngineBridge.Failure {
                    switch failure {
                    case .stopped, .timeout:
                        sendErrors[chat] = "Consegna incerta. Controlla la conversazione prima di inviare di nuovo."
                    default:
                        sendErrors[chat] = error.localizedDescription
                    }
                } else {
                    sendErrors[chat] = error.localizedDescription
                }
            }
        }
    }

    @discardableResult
    func beginReply(_ messageID: String, in chat: ChatKey) -> Bool {
        guard selection == chat, edits[chat] == nil, !sending.contains(chat),
              let message = messages.first(where: { $0.id == messageID }) else { return false }
        let quote = MessageQuote(id: message.id, sender: message.outgoing ? "Tu" : message.sender, text: message.preview)
        replies[chat] = MessageReply(quote: quote)
        return true
    }

    @discardableResult
    func cancelReply(in chat: ChatKey, token: UUID) -> Bool {
        guard selection == chat, edits[chat] == nil, replies[chat]?.token == token,
              !sending.contains(chat) else { return false }
        replies[chat] = nil
        return true
    }

    @discardableResult
    func beginEdit(_ messageID: String, in chat: ChatKey) -> Bool {
        guard selection == chat, !sending.contains(chat),
              let message = messages.first(where: { $0.id == messageID && $0.isEditableText }) else { return false }
        if let edit = edits[chat] { return edit.messageID == messageID && !edit.saving }
        stopTyping(for: chat)
        edits[chat] = MessageEdit(messageID: message.id, original: message.text, text: message.text)
        return true
    }

    func updateEdit(_ text: String, in chat: ChatKey, token: UUID) {
        guard selection == chat, let edit = edits[chat], edit.token == token, !edit.saving else { return }
        edits[chat]?.text = text
    }

    func cancelEdit(in chat: ChatKey, token: UUID) {
        guard selection == chat, let edit = edits[chat], edit.token == token, !edit.saving else { return }
        edits[chat] = nil
    }

    func saveEdit(in chat: ChatKey, token: UUID) async {
        guard selection == chat, connectionError == nil,
              let edit = edits[chat], edit.token == token, edit.canSave else { return }
        edits[chat]?.saving = true
        edits[chat]?.error = nil
        do {
            _ = try await bridge.request("edit", chat: chat, text: edit.text, messageID: edit.messageID,
                                         as: EmptyResult.self)
            if edits[chat]?.token == edit.token { edits[chat] = nil }
            if selection == chat {
                if let index = historicalMessages?.firstIndex(where: { $0.id == edit.messageID }) {
                    historicalMessages?[index].text = edit.text
                    historicalMessages?[index].edited = true
                }
                reloadThread()
            }
            coalesceRefresh()
        } catch {
            guard edits[chat]?.token == edit.token else { return }
            edits[chat]?.saving = false
            switch error {
            case EngineBridge.Failure.stopped, EngineBridge.Failure.timeout:
                edits[chat]?.error = "Esito incerto. Controlla se la modifica è stata applicata prima di riprovare."
            default:
                edits[chat]?.error = error.localizedDescription
            }
        }
    }

    func manage(_ provider: Provider) {
        stopTyping()
        accountError = nil
        accountSheet = provider
    }

    func authenticate(_ value: String, provider: Provider) {
        guard !submittingAccount else { return }
        submittingAccount = true
        accountError = nil
        Task {
            defer { submittingAccount = false }
            do {
                _ = try await bridge.request("auth", provider: provider, text: value, as: EmptyResult.self)
                coalesceRefresh()
            } catch {
                if accountSheet == provider { accountError = error.localizedDescription }
            }
        }
    }

    private func refresh(reloadSelected: Bool) async {
        let preferenceAcknowledgments = chatPreferencesAwaitingSnapshot
        chatPreferencesAwaitingSnapshot.removeAll()
        defer {
            updatingChatPreferences.subtract(preferenceAcknowledgments)
            refreshing = false
            if queuedRefresh {
                queuedRefresh = false
                let reload = queuedReloadSelected
                queuedReloadSelected = false
                if connectionError == nil { requestRefresh(reloadSelected: reload) }
            }
        }
        do {
            let previousMode = snapshot?.mode
            let latest = try await bridge.request("snapshot", as: Snapshot.self)
            let previousChat = selectedChat
            let recovered = connectionError != nil
            snapshot = latest
            connectionError = nil
            retryDelay = 1
            reconnect?.cancel()
            reconnect = nil
            if recovered { readBackoff.removeAll() }
            if previousMode == nil || recovered { bridge.setForeground(isForeground) }
            if previousMode != latest.mode {
                select(nil)
                if latest.mode == .demo {
                    if providerFilter == .discord { providerFilter = nil }
                    if accountSheet == .discord { accountSheet = nil }
                }
                drafts.removeAll()
                attachments.removeAll()
                sendErrors.removeAll()
                edits.removeAll()
                replies.removeAll()
            }
            if let target = notificationTarget {
                if revealNotification(target) { return }
                if !queuedRefresh { notificationTarget = nil }
            }
            if previousMode == nil, latest.mode == .demo, selection == nil {
                select(pinnedChats.first ?? chats.first)
            } else if let selection, !latest.chats.contains(where: { $0.id == selection }) {
                select(nil)
            } else if let chat = selectedChat,
                      reloadSelected || recovered || threadError != nil || chat.hasMessageChanges(since: previousChat) {
                reloadThread()
            }
        } catch {
            connectionError = error.localizedDescription
            stopTyping()
            scheduleReconnect()
        }
    }

    private func coalesceRefresh() {
        guard eventRefresh == nil else { return }
        eventRefresh = Task {
            try? await Task.sleep(for: .milliseconds(150))
            eventRefresh = nil
            requestRefresh(reloadSelected: false)
        }
    }

    private func scheduleReconnect() {
        guard reconnect == nil else { return }
        let delay = retryDelay
        retryDelay = min(retryDelay * 2, 15)
        reconnect = Task {
            do { try await Task.sleep(for: .seconds(delay)) } catch { return }
            reconnect = nil
            requestRefresh()
        }
    }
}

extension InboxModel {
    var onIncoming: ((IncomingMessage) -> Void)? {
        get { bridge.onIncoming }
        set { bridge.onIncoming = newValue }
    }

    func openNotification(_ target: ChatKey) {
        notificationTarget = nil
        guard !revealNotification(target) else { return }
        // The arrival event may precede the snapshot that introduces this chat.
        notificationTarget = target
        requestRefresh()
    }

    private func revealNotification(_ target: ChatKey) -> Bool {
        guard let chat = snapshot?.chats.first(where: { $0.id == target }) else { return false }
        if let providerFilter, providerFilter != target.provider { filter(by: nil) }
        unreadOnly = false
        let alreadySelected = selection == target
        select(chat, userInitiated: true)
        if alreadySelected { showLatest(in: target) }
        return true
    }
}
