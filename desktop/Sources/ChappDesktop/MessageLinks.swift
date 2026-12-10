import AppKit

@MainActor
enum MessageLinks {
    private static let detector = try? NSDataDetector(types: NSTextCheckingResult.CheckingType.link.rawValue)

    static func attributedText(_ text: String) -> NSAttributedString {
        let attributed = NSMutableAttributedString(string: text)
        let matches = detector?.matches(in: text, range: NSRange(text.startIndex..., in: text)) ?? []
        for match in matches {
            guard let scheme = match.url?.scheme?.lowercased(), scheme == "http" || scheme == "https",
                  let range = Range(match.range, in: text) else { continue }

            let linkText = trimmingUnmatchedParentheses(from: text[range])
            let prefix = linkText.prefix(8).lowercased()
            let hasWebScheme = prefix.hasPrefix("http://") || prefix.hasPrefix("https://")
            if !hasWebScheme, range.lowerBound != text.startIndex {
                let preceding = text[text.index(before: range.lowerBound)]
                // Data Detectors may match only the domain in a scheme or path.
                guard preceding != ":", preceding != "/", preceding != "@" else { continue }
            }

            let address = hasWebScheme ? String(linkText) : "https://\(linkText)"
            guard let components = URLComponents(string: address),
                  let host = components.host, !host.isEmpty,
                  components.rangeOfPort == nil || components.port.map((1...65535).contains) == true,
                  let url = components.url else { continue }

            let linkRange = NSRange(linkText.startIndex..<linkText.endIndex, in: text)
            attributed.addAttribute(.link, value: url, range: linkRange)
        }
        return attributed
    }

    private static func trimmingUnmatchedParentheses(from text: Substring) -> Substring {
        guard text.last == ")" else { return text }

        let surplus = text.count(where: { $0 == ")" }) - text.count(where: { $0 == "(" })
        let trailing = text.reversed().prefix(while: { $0 == ")" }).count
        return text.dropLast(min(max(0, surplus), trailing))
    }
}
