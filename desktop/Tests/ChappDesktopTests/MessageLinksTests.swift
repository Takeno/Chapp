@testable import ChappDesktop
import AppKit
import Testing

@MainActor
struct MessageLinksTests {
    @Test
    func keepsLiteralTextAndLinksOnlyTheURLRange() {
        let text = "👩‍💻 **Ciao** (https://example.com/a?q=1#test),\nhttps://example.com/a?q=1#test!"
        let attributed = MessageLinks.attributedText(text)
        let links = links(in: attributed)

        #expect(attributed.string == text)
        #expect(links.map(\.label) == [
            "https://example.com/a?q=1#test", "https://example.com/a?q=1#test",
        ])
        #expect(links.map(\.address) == [
            "https://example.com/a?q=1#test", "https://example.com/a?q=1#test",
        ])
    }

    @Test
    func usesHTTPSForBareLinksAndKeepsExplicitHTTP() {
        let text = "example.com/news, www.example.org and http://example.net"
        let attributed = MessageLinks.attributedText(text)

        #expect(attributed.string == text)
        #expect(links(in: attributed).map(\.address) == [
            "https://example.com/news", "https://www.example.org", "http://example.net",
        ])
    }

    @Test
    func keepsBalancedParenthesesInURLsAndLeavesWrappingPunctuationPlain() {
        let text = "(https://example.com/Example_(test))."
        let attributed = MessageLinks.attributedText(text)

        #expect(attributed.string == text)
        #expect(links(in: attributed).map(\.address) == [
            "https://example.com/Example_(test)",
        ])
    }

    @Test(arguments: [
        "", "👋 ordinary text", "file:///tmp/report.txt", "javascript:alert(1)",
        "javascript:example.com", "myapp://example.com", "ftp://example.com",
        "person@example.com", "https://", "https:///example.com", "https://example.com:70000",
    ])
    func leavesNonWebLinksAndOrdinaryTextPlain(_ text: String) {
        let attributed = MessageLinks.attributedText(text)

        #expect(attributed.string == text)
        #expect(links(in: attributed).isEmpty)
    }

    private func links(in text: NSAttributedString) -> [(label: String, address: String)] {
        let string = text.string as NSString
        var links: [(label: String, address: String)] = []
        text.enumerateAttribute(.link, in: NSRange(location: 0, length: text.length)) { value, range, _ in
            guard let url = value as? URL else { return }
            links.append((string.substring(with: range), url.absoluteString))
        }
        return links
    }
}
