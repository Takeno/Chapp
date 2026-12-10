import Foundation

enum Provider: String, CaseIterable, Codable, Hashable, Identifiable {
    case whatsapp
    case telegram
    case discord

    var id: String { rawValue }

    var name: String {
        switch self {
        case .whatsapp: "WhatsApp"
        case .telegram: "Telegram"
        case .discord: "Discord"
        }
    }

    var supportsMedia: Bool { self != .discord }
    var supportsReactions: Bool { self != .discord }
    var sendsTyping: Bool { self != .discord }
}

struct Account: Decodable, Identifiable {
    let provider: Provider
    let state: String
    let detail: String?
    let challenge: String?

    var id: Provider { provider }
}

struct ChatKey: Hashable {
    let provider: Provider
    let rawID: String
}

struct Chat: Decodable, Identifiable {
    let provider: Provider
    let rawID: String
    let title: String
    let preview: String
    let time: Int64
    let unread: Int
    let typing: [String]?
    let messageRevision: Int64?
    let readPending: Bool?
    let needsReadSync: Bool?
    let mutedUntil: Int64?
    let pinned: Bool?

    var id: ChatKey { ChatKey(provider: provider, rawID: rawID) }
    var displayTitle: String { title.isEmpty ? "Conversazione senza nome" : title }
    var awaitsReadAcknowledgment: Bool { unread > 0 || needsReadSync == true }
    var isPinned: Bool { pinned == true }

    func isMuted(at now: Date) -> Bool {
        mutedUntil == -1 || muteExpiration(after: now) != nil
    }

    func muteExpiration(after now: Date) -> Date? {
        guard let mutedUntil, mutedUntil > 0 else { return nil }
        let expiration = ChatTime.date(mutedUntil)
        return expiration > now ? expiration : nil
    }

    var typingStatus: String? {
        guard let typing, !typing.isEmpty else { return nil }
        let names = typing.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
        if names.count == 1 {
            return names[0].isEmpty ? "Sta scrivendo…" : "\(names[0]) sta scrivendo…"
        }
        if names.count == 2 && names.allSatisfy({ !$0.isEmpty }) {
            return "\(names[0]) e \(names[1]) stanno scrivendo…"
        }
        return "Più persone stanno scrivendo…"
    }

    func hasMessageChanges(since previous: Chat?) -> Bool {
        guard let previous else { return true }
        return messageRevision != previous.messageRevision || time != previous.time
            || preview != previous.preview || unread > previous.unread
    }

    enum CodingKeys: String, CodingKey {
        case provider, rawID = "id", title, preview, time, unread, typing, messageRevision, readPending, needsReadSync
        case mutedUntil, pinned
    }
}

struct Message: Decodable, Identifiable {
    let id: String
    let sender: String
    var text: String
    let time: Int64
    let outgoing: Bool
    let avatarID: String?
    var edited: Bool?
    let replyTo: MessageQuote?
    let media: MessageMedia?
    let unsupported: UnsupportedMessage?
    var lastSent: Bool?
    var lastReadAt: Int64?
    private let reactionSummary: [MessageReaction]?

    var reactions: [MessageReaction] { reactionSummary ?? [] }

    private enum CodingKeys: String, CodingKey {
        case id, sender, text, time, outgoing, avatarID, edited, replyTo, media, unsupported, lastSent, lastReadAt
        case reactionSummary = "reactions"
    }

    var preview: String {
        if !text.isEmpty { return text }
        if let media { return media.label }
        return unsupported == nil ? "" : UnsupportedMessage.title
    }

    var isEditableText: Bool { outgoing && media == nil && unsupported == nil }

    var receiptLabel: String? {
        guard outgoing else { return nil }
        if let lastReadAt {
            if lastReadAt > 0 { return "Letto alle \(ChatTime.clock(lastReadAt))" }
            if lastReadAt == -1 { return "Letto" }
        }
        return lastSent == true ? "Inviato" : nil
    }
}

struct MessageReaction: Decodable, Equatable, Identifiable {
    let emoji: String
    let count: Int
    let mine: Bool

    var id: String { emoji }

    private enum CodingKeys: String, CodingKey {
        case emoji, count, mine
    }

    init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        emoji = try fields.decode(String.self, forKey: .emoji)
        count = try fields.decode(Int.self, forKey: .count)
        mine = try fields.decodeIfPresent(Bool.self, forKey: .mine) ?? false
    }
}

struct UnsupportedMessage: Decodable {
    static let title = "Unsupported message"

    let kind: String
}

struct MessageQuote: Decodable {
    let id: String
    let sender: String
    let text: String

    var preview: String { text.isEmpty ? "Messaggio originale non disponibile" : text }
}

struct Snapshot: Decodable {
    enum Mode: String, Decodable {
        case demo
        case live
    }

    let mode: Mode
    let accounts: [Account]
    let chats: [Chat]

    var unreadCount: Int { chats.reduce(0) { $0 + $1.unread } }

    private enum CodingKeys: String, CodingKey {
        case mode, accounts, chats
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        mode = try values.decode(Mode.self, forKey: .mode)
        accounts = try values.decodeIfPresent([Account].self, forKey: .accounts) ?? []
        chats = try values.decodeIfPresent([Chat].self, forKey: .chats) ?? []
    }
}

struct EmptyResult: Decodable {}

enum ChatTime {
    private static let locale = Locale(identifier: "it_IT")

    static func date(_ seconds: Int64) -> Date {
        Date(timeIntervalSince1970: TimeInterval(seconds))
    }

    static func clock(_ seconds: Int64) -> String {
        guard seconds > 0 else { return "" }
        return date(seconds).formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits).locale(locale))
    }

    static func inbox(_ seconds: Int64) -> String {
        if seconds <= 0 { return "" }
        let date = date(seconds)
        if Calendar.current.isDateInToday(date) { return clock(seconds) }
        if Calendar.current.isDateInYesterday(date) { return "Ieri" }
        return date.formatted(.dateTime.day().month(.abbreviated).locale(locale))
    }

    static func day(_ seconds: Int64) -> String {
        guard seconds > 0 else { return "" }
        let date = date(seconds)
        if Calendar.current.isDateInToday(date) { return "Oggi" }
        if Calendar.current.isDateInYesterday(date) { return "Ieri" }
        return date.formatted(.dateTime.day().month(.wide).year().locale(locale))
    }

    static func sameDay(_ left: Int64, _ right: Int64) -> Bool {
        Calendar.current.isDate(date(left), inSameDayAs: date(right))
    }
}
