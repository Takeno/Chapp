@testable import ChappDesktop
import Foundation
import Testing

struct MessageReceiptTests {
    @Test
    func onlyAnnotatedOutgoingMessagesShowReceipts() throws {
        #expect(try message().receiptLabel == nil)
        #expect(try message(lastSent: false).receiptLabel == nil)
        #expect(try message(lastSent: true).receiptLabel == "Inviato")
        #expect(try message(outgoing: false, lastSent: true, lastReadAt: -1).receiptLabel == nil)
    }

    @Test
    func readReceiptTakesPriorityAndIncludesTheTimeWhenAvailable() throws {
        let localTime = try #require(Calendar.current.date(from: DateComponents(
            year: 2026, month: 1, day: 10, hour: 9, minute: 7
        )))
        let timestamp = Int64(localTime.timeIntervalSince1970)
        #expect(try message(lastReadAt: timestamp).receiptLabel == "Letto alle 09:07")
        #expect(try message(lastSent: true, lastReadAt: timestamp).receiptLabel == "Letto alle 09:07")
        #expect(try message(lastSent: true, lastReadAt: -1).receiptLabel == "Letto")
        #expect(try message(lastSent: true, lastReadAt: 0).receiptLabel == "Inviato")
    }

    private func message(outgoing: Bool = true, lastSent: Bool? = nil, lastReadAt: Int64? = nil) throws -> Message {
        var fields: [String: Any] = [
            "id": "m", "sender": "Tu", "text": "Ciao", "time": 0, "outgoing": outgoing,
        ]
        if let lastSent { fields["lastSent"] = lastSent }
        if let lastReadAt { fields["lastReadAt"] = lastReadAt }
        let data = try JSONSerialization.data(withJSONObject: fields)
        return try JSONDecoder().decode(Message.self, from: data)
    }
}
