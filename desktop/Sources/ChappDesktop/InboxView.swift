import AppKit
import SwiftUI

struct InboxView: View {
    @Bindable var model: InboxModel
    @State private var composerFocusRequest: UUID?
    @State private var muteClock = Date.now

    private struct MuteSchedule: Equatable {
        let now: Date
        let nextExpiration: Date?
    }

    private static let chatRowSpacing: CGFloat = 4

    var body: some View {
        let muteSchedule = MuteSchedule(now: muteClock, nextExpiration: model.nextMuteExpiration(after: muteClock))
        HStack(spacing: 0) {
            accountRail
            inbox.frame(width: 328)
            Rectangle().fill(Theme.frame).frame(width: 1).accessibilityHidden(true)
            conversation
        }
        .foregroundStyle(Theme.primary)
        .ignoresSafeArea(.container, edges: .top)
        .sheet(item: $model.accountSheet) { provider in
            AccountSheet(provider: provider, model: model)
        }
        .alert("Impossibile aggiornare la conversazione",
               isPresented: Binding(get: { model.chatPreferenceError != nil }, set: {
                   if !$0 { model.chatPreferenceError = nil }
               }),
               presenting: model.chatPreferenceError) { _ in
            Button("OK", role: .cancel) {}
        } message: { error in
            Text(error)
        }
        .task(id: muteSchedule) {
            guard let expiration = muteSchedule.nextExpiration else { return }
            do {
                try await Task.sleep(for: .seconds(max(0, expiration.timeIntervalSinceNow)))
                if !Task.isCancelled { muteClock = .now }
            } catch {}
        }
        .onAppear { model.setForeground(NSApp.isActive) }
        .onReceive(NotificationCenter.default.publisher(for: .NSSystemClockDidChange)) { _ in
            muteClock = .now
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            muteClock = .now
            model.setForeground(true)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didResignActiveNotification)) { _ in
            model.setForeground(false)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in
            model.setForeground(false)
        }
        .onDisappear { model.setForeground(false) }
    }

    private var accountRail: some View {
        VStack(spacing: 16) {
            railButton("Tutti i servizi", symbol: "tray.full.fill", selected: model.providerFilter == nil) {
                model.filter(by: nil)
            }
            RoundedRectangle(cornerRadius: 1)
                .fill(Theme.railText.opacity(0.19))
                .frame(width: 26, height: 1)
                .accessibilityHidden(true)

            ForEach(model.availableProviders) { provider in
                railButton(provider.name, selected: model.providerFilter == provider) {
                    model.filter(by: provider)
                } content: {
                    ProviderMark(provider: provider, size: 29)
                }
                .contextMenu {
                    Button("Gestisci \(provider.name)…") { model.manage(provider) }
                }
            }

            Spacer()
            Menu {
                ForEach(model.availableProviders) { provider in
                    Button("Gestisci \(provider.name)…") { model.manage(provider) }
                }
            } label: {
                Image(systemName: "slider.horizontal.3")
                    .font(.system(size: 17, weight: .medium))
                    .foregroundStyle(Theme.railText)
                    .frame(width: 44, height: 42)
                    .contentShape(Rectangle())
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
            .help("Gestisci account")
            .accessibilityLabel("Gestisci account")
        }
        .padding(.top, 47)
        .padding(.bottom, 14)
        .frame(width: 76)
        .background(Theme.rail)
    }

    private func railButton(
        _ title: String, symbol: String, selected: Bool, action: @escaping () -> Void
    ) -> some View {
        railButton(title, selected: selected, action: action) {
            Image(systemName: symbol)
                .font(.system(size: 18, weight: .medium))
                .foregroundStyle(selected ? Theme.railAccent : Theme.railText)
        }
    }

    private func railButton<Content: View>(
        _ title: String, selected: Bool, action: @escaping () -> Void, @ViewBuilder content: () -> Content
    ) -> some View {
        Button(action: action) {
            content()
                .frame(width: 44, height: 42)
                .background(selected ? Theme.railAccent.opacity(0.14) : .clear,
                            in: RoundedRectangle(cornerRadius: 11))
                .contentShape(Rectangle())
                .background(alignment: .leading) {
                    if selected {
                        Capsule().fill(Theme.railAccent)
                            .frame(width: 3, height: 20)
                            .offset(x: -13)
                    }
                }
        }
        .buttonStyle(.plain)
        .help(title)
        .accessibilityLabel(title)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }

    private var inbox: some View {
        VStack(spacing: 0) {
            HStack(alignment: .center) {
                Text(model.providerFilter?.name ?? "Messaggi")
                    .font(.system(size: 31, weight: .semibold))
                    .tracking(-1.05)
                    .accessibilityAddTraits(.isHeader)
                Spacer(minLength: 8)
                if model.snapshot?.mode == .demo { demoBadge }
            }
            .padding(.horizontal, 22)
            .padding(.top, 45)
            .padding(.bottom, 15)

            pinnedSection
            inboxFilters

            if let error = model.connectionError {
                HStack(alignment: .center, spacing: 8) {
                    Image(systemName: "wifi.slash")
                        .accessibilityHidden(true)
                    Text(error).font(.system(size: 11)).lineLimit(4)
                    Spacer(minLength: 4)
                    Button("Riprova") { model.requestRefresh() }
                        .buttonStyle(.borderless)
                        .font(.system(size: 11, weight: .semibold))
                }
                .foregroundStyle(Theme.warning)
                .padding(.horizontal, 13)
                .padding(.vertical, 9)
                .background(Theme.input, in: RoundedRectangle(cornerRadius: 9))
                .padding(.horizontal, 15)
                .padding(.bottom, 8)
            }

            chatList
            statusFooter
        }
        .background(Theme.list)
    }

    private var inboxFilters: some View {
        HStack(spacing: 5) {
            filterButton("Tutte", unreadOnly: false)
            filterButton("Da leggere", unreadOnly: true)
            Spacer()
            if let provider = model.providerFilter, model.snapshot?.mode == .live {
                Button {
                    model.manage(provider)
                } label: {
                    Image(systemName: "person.crop.circle")
                        .font(.system(size: 17))
                        .foregroundStyle(Theme.accent)
                }
                .buttonStyle(.plain)
                .help("Gestisci \(provider.name)")
                .accessibilityLabel("Gestisci \(provider.name)")
            }
        }
        .padding(.horizontal, 22)
        .padding(.bottom, 14)
    }

    @ViewBuilder
    private var pinnedSection: some View {
        let chats = model.pinnedChats
        if !chats.isEmpty {
            let visibleRows = min(chats.count, 3)
            VStack(alignment: .leading, spacing: 5) {
                Label("Fissate", systemImage: "pin")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(Theme.secondary)
                    .accessibilityAddTraits(.isHeader)
                    .padding(.horizontal, 22)
                ScrollView {
                    chatRows(chats)
                }
                .scrollIndicators(chats.count > visibleRows ? .visible : .hidden)
                .frame(height: CGFloat(visibleRows) * ChatRow.height + CGFloat(visibleRows - 1) * Self.chatRowSpacing)
                .accessibilityLabel("Conversazioni fissate")
            }
            .padding(.bottom, 12)
        }
    }

    private var demoBadge: some View {
        Label("Demo", systemImage: "sparkle")
            .font(.system(size: 11, weight: .semibold))
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 9)
            .padding(.vertical, 5)
            .background(Theme.selection, in: Capsule())
            .help("Conversazioni di esempio salvate in locale")
    }

    private func filterButton(_ title: String, unreadOnly: Bool) -> some View {
        let active = model.unreadOnly == unreadOnly
        return Button {
            model.unreadOnly = unreadOnly
        } label: {
            Text(title)
                .font(.system(size: 12, weight: active ? .semibold : .medium))
                .foregroundStyle(active ? Theme.accent : Theme.secondary)
                .padding(.horizontal, 12)
                .frame(height: 30)
                .background(active ? Theme.selection : .clear, in: Capsule())
                .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(active ? .isSelected : [])
    }

    @ViewBuilder
    private var chatList: some View {
        if let snapshot = model.snapshot {
            if model.chats.isEmpty {
                VStack(spacing: 0) {
                    Spacer()
                    if !model.pinnedChats.isEmpty {
                        Text(model.unreadOnly ? "Nessun’altra conversazione da leggere" : "Nessun’altra conversazione")
                            .font(.system(size: 12))
                            .foregroundStyle(Theme.secondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 22)
                    } else if model.unreadOnly {
                        EmptyPanel(symbol: "checkmark", title: "Tutto letto",
                                   message: "Qui appariranno le conversazioni con messaggi da leggere.")
                    } else {
                        EmptyPanel(symbol: "tray", title: "Nessuna conversazione",
                                   message: "Le conversazioni appariranno qui quando saranno disponibili.")
                        if snapshot.mode == .live, let provider = model.providerFilter {
                            Button("Gestisci \(provider.name)") { model.manage(provider) }
                                .buttonStyle(.bordered)
                        }
                    }
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    chatRows(model.chats)
                        .padding(.bottom, 10)
                }
                .accessibilityLabel("Conversazioni")
            }
        } else if model.connectionError == nil {
            ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
                .accessibilityLabel("Caricamento delle conversazioni")
        } else {
            Spacer()
        }
    }

    private func chatRows(_ chats: [Chat]) -> some View {
        LazyVStack(spacing: Self.chatRowSpacing) {
            ForEach(chats) { chat in
                ChatRow(chat: chat, model: model, selected: model.selection == chat.id,
                        muted: chat.isMuted(at: max(muteClock, .now)),
                        typing: model.connectionError == nil ? chat.typingStatus : nil) {
                    model.select(chat, userInitiated: true)
                    composerFocusRequest = UUID()
                }
            }
        }
        .padding(.horizontal, 12)
    }

    private var statusFooter: some View {
        VStack(spacing: 0) {
            Rectangle().fill(Theme.frame).frame(height: 1)
            HStack(spacing: 7) {
                Image(systemName: model.connectionError == nil ? "circle.fill" : "exclamationmark.circle.fill")
                    .font(.system(size: model.connectionError == nil ? 6 : 12))
                    .foregroundStyle(model.connectionError == nil ? Theme.accent : Theme.warning)
                    .accessibilityHidden(true)
                Text(footerStatus)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Theme.secondary)
                Spacer()
                if model.snapshot?.mode == .live {
                    Menu {
                        ForEach(model.availableProviders) { provider in
                            Button(provider.name) { model.manage(provider) }
                        }
                    } label: {
                        Text("Account")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(Theme.accent)
                    }
                    .menuStyle(.borderlessButton)
                    .fixedSize()
                    .accessibilityLabel("Gestisci account")
                }
            }
            .padding(.horizontal, 22)
            .frame(height: 41)
        }
    }

    private var footerStatus: String {
        if model.connectionError != nil { return "Motore locale scollegato" }
        guard let snapshot = model.snapshot else { return "Connessione in corso…" }
        if snapshot.mode == .demo { return "Conversazioni di esempio" }
        let connected = snapshot.accounts.filter { $0.state == "ready" }.count
        return switch connected {
        case 0: "Nessun account collegato"
        case 1: "1 account collegato"
        default: "\(connected) account collegati"
        }
    }

    @ViewBuilder
    private var conversation: some View {
        if let chat = model.selectedChat {
            ConversationView(chat: chat, model: model, focusRequest: composerFocusRequest)
                .id(chat.id)
        } else {
            VStack {
                if model.snapshot?.mode == .live, model.snapshot?.chats.isEmpty == true {
                    EmptyPanel(symbol: "link", title: "Collega i tuoi account",
                               message: "Scegli un servizio per collegare il tuo account.")
                    HStack {
                        ForEach(model.availableProviders) { provider in
                            Button(provider.name) { model.manage(provider) }
                                .buttonStyle(.bordered)
                        }
                    }
                } else {
                    EmptyPanel(symbol: "bubble.left.and.bubble.right", title: "Apri una conversazione",
                               message: "Seleziona una chat dalla lista dei messaggi.")
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Theme.paper)
        }
    }
}

private struct ChatRow: View {
    private static let avatarSize: CGFloat = 42
    private static let verticalPadding: CGFloat = 10
    static var height: CGFloat { avatarSize + 2 * verticalPadding }

    let chat: Chat
    let model: InboxModel
    let selected: Bool
    let muted: Bool
    let typing: String?
    let action: () -> Void

    @State private var hovered = false

    private var summary: String {
        if let typing { return typing }
        return chat.preview.isEmpty ? "Nessun messaggio" : chat.preview
    }

    var body: some View {
        Button(action: action) {
            HStack(spacing: 12) {
                PeerAvatar(peer: chat.id, name: chat.displayTitle, size: Self.avatarSize, model: model)
                    .overlay(alignment: .bottomTrailing) {
                        ProviderMark(provider: chat.provider, size: 17)
                            .padding(2)
                            .background(selected ? Theme.selection : Theme.list, in: Circle())
                            .offset(x: 4, y: 3)
                    }

                VStack(alignment: .leading, spacing: 5) {
                    HStack(spacing: 5) {
                        Text(chat.displayTitle)
                            .font(.system(size: 13, weight: .semibold))
                            .lineLimit(1)
                        if muted {
                            Image(systemName: "bell.slash")
                                .font(.system(size: 10, weight: .medium))
                                .foregroundStyle(Theme.secondary)
                                .help("Notifiche silenziate")
                                .accessibilityHidden(true)
                        }
                    }
                    Text(summary)
                        .font(.system(size: 12, weight: typing != nil || chat.unread > 0 ? .medium : .regular))
                        .foregroundStyle(typing != nil ? Theme.accent : Theme.secondary)
                        .lineLimit(1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                VStack(alignment: .trailing, spacing: 5) {
                    Text(ChatTime.inbox(chat.time))
                        .font(.system(size: 10, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(chat.unread > 0 ? Theme.accent : Theme.secondary)
                        .lineLimit(1)
                    if chat.unread > 0 {
                        Text(chat.unread > 99 ? "99+" : String(chat.unread))
                            .font(.system(size: 9, weight: .semibold))
                            .monospacedDigit()
                            .foregroundStyle(Theme.onAccent)
                            .padding(.horizontal, 5)
                            .frame(minWidth: 17, minHeight: 17)
                            .background(Theme.accent, in: Capsule())
                    } else {
                        Spacer(minLength: 0)
                    }
                }
                .frame(height: 34)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, Self.verticalPadding)
            .background(selected ? Theme.selection : hovered ? Theme.selection.opacity(0.44) : .clear,
                        in: RoundedRectangle(cornerRadius: 12))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .onHover { hovered = $0 }
        .accessibilityLabel(Text([chat.displayTitle, chat.provider.name, summary, ChatTime.inbox(chat.time)]
            .filter { !$0.isEmpty }.joined(separator: ", ")))
        .accessibilityValue(accessibilityStatus)
        .accessibilityAddTraits(selected ? .isSelected : [])
        .contextMenu { chatActions }
    }

    private var accessibilityStatus: String {
        [
            chat.isPinned ? "Fissata" : nil,
            muted ? "Notifiche silenziate" : nil,
            chat.unread > 0 ? "\(chat.unread) da leggere" : nil
        ].compactMap { $0 }.joined(separator: ", ")
    }

    @ViewBuilder
    private var chatActions: some View {
        let pending = model.updatingChatPreferences.contains(chat.id)
        Button {
            changePreference(.pinned(!chat.isPinned))
        } label: {
            Label(chat.isPinned ? "Rimuovi dalle fissate" : "Fissa in alto",
                  systemImage: chat.isPinned ? "pin.slash" : "pin")
        }
        .disabled(pending)

        Divider()

        Menu {
            Button("1 ora") { mute(for: 3_600) }
            Button("8 ore") { mute(for: 8 * 3_600) }
            Button("1 settimana") { mute(for: 7 * 24 * 3_600) }
            Button("Sempre") { changePreference(.mutedUntil(-1)) }
        } label: {
            Label(chat.provider == .discord ? "Silenzia in Chapp" : "Silenzia", systemImage: "bell.slash")
        }
        .disabled(pending)

        if muted {
            Button {
                changePreference(.mutedUntil(0))
            } label: {
                Label(chat.provider == .discord ? "Riattiva notifiche in Chapp" : "Riattiva notifiche", systemImage: "bell")
            }
            .disabled(pending)
        }
    }

    private func mute(for seconds: Int64) {
        changePreference(.mutedUntil(Int64(Date.now.timeIntervalSince1970) + seconds))
    }

    private func changePreference(_ change: InboxModel.ChatPreferenceChange) {
        Task { await model.updateChatPreference(change, in: chat.id) }
    }
}
