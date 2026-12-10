@testable import ChappDesktop
import Foundation
import Testing

struct ChatTests {
    @Test
    func typingUpdatesLeaveHistoryUnchanged() throws {
        let baseline = try chat(typing: "null", revision: 3)
        let anonymous = try chat(typing: #"[""]"#, revision: 3)
        let group = try chat(typing: #"["Ada","Lia"]"#, revision: 3)
        let historicalMessage = try chat(typing: "null", revision: 4)

        #expect(baseline.typingStatus == nil)
        #expect(anonymous.typingStatus == "Sta scrivendo…")
        #expect(group.typingStatus == "Ada e Lia stanno scrivendo…")
        #expect(!anonymous.hasMessageChanges(since: baseline))
        #expect(!group.hasMessageChanges(since: anonymous))
        #expect(historicalMessage.hasMessageChanges(since: group))
    }

    @Test(arguments: [Provider.telegram, .whatsapp, .discord])
    func readAcknowledgmentUsesTheSameGateForAllServices(provider: Provider) throws {
        let baseline = try chat(typing: "null", revision: 3, provider: provider)
        let unread = try chat(typing: "null", revision: 3, provider: provider, unread: 2)
        let pendingHorizon = try chat(typing: "null", revision: 3, provider: provider, needsReadSync: true)
        #expect(!baseline.awaitsReadAcknowledgment)
        #expect(unread.awaitsReadAcknowledgment)
        #expect(pendingHorizon.awaitsReadAcknowledgment)
    }

    @Test
    func missingTimestampsHaveNoDateOrTimeLabel() {
        #expect(ChatTime.inbox(0).isEmpty)
        #expect(ChatTime.day(0).isEmpty)
        #expect(ChatTime.clock(0).isEmpty)
    }

    @Test
    func muteExpiresAtItsDeadlineAndIndefiniteMuteHasNoDeadline() throws {
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        let deadline = now.addingTimeInterval(1)
        let timed = try chat(typing: "null", revision: 3, mutedUntil: 1_800_000_001)
        let indefinite = try chat(typing: "null", revision: 3, mutedUntil: -1)
        let explicitlyUnmuted = try chat(typing: "null", revision: 3, mutedUntil: 0)
        let missing = try chat(typing: "null", revision: 3)

        #expect(timed.isMuted(at: now))
        #expect(timed.muteExpiration(after: now) == deadline)
        #expect(!timed.isMuted(at: deadline))
        #expect(timed.muteExpiration(after: deadline) == nil)
        #expect(indefinite.isMuted(at: deadline))
        #expect(indefinite.muteExpiration(after: now) == nil)
        #expect(!explicitlyUnmuted.isMuted(at: now))
        #expect(!missing.isMuted(at: now))
        #expect(!missing.isPinned)
        #expect(!timed.hasMessageChanges(since: missing))
    }

    private func chat(
        typing: String, revision: Int, provider: Provider = .telegram, unread: Int = 0,
        needsReadSync: Bool = false, mutedUntil: Int64? = nil
    ) throws -> Chat {
        let mute = mutedUntil.map { ",\"mutedUntil\":\($0)" } ?? ""
        let json = """
        {"provider":"\(provider.rawValue)","id":"g1","title":"Gruppo","preview":"Ciao","time":1800000000,
         "unread":\(unread),"typing":\(typing),"messageRevision":\(revision),"needsReadSync":\(needsReadSync)\(mute)}
        """
        return try JSONDecoder().decode(Chat.self, from: Data(json.utf8))
    }
}
