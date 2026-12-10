import AppKit
import SwiftUI

enum Theme {
    static let rail = Color(hex: 0x182D27)
    static let railText = Color(hex: 0xD6E8DE)
    static let railAccent = Color(hex: 0xC9F39C)
    static let list = adaptive(light: 0xF5F8F3, dark: 0x192521)
    static let paper = adaptive(light: 0xFEFEFB, dark: 0x202C27)
    static let frame = adaptive(light: 0xDCE5DD, dark: 0x35463D)
    static let primary = adaptive(light: 0x1C3027, dark: 0xF0F6EF)
    static let secondary = adaptive(light: 0x526760, dark: 0xB0C7BD)
    static let accent = adaptive(light: 0x225C45, dark: 0xA9E3C2)
    static let onAccent = adaptive(light: 0xFFFFFF, dark: 0x17342A)
    static let selection = adaptive(light: 0xE1EEE3, dark: 0x2F4639)
    static let input = adaptive(light: 0xFFFFFF, dark: 0x25342C)
    static let incoming = adaptive(light: 0xEEF2EC, dark: 0x31423A)
    static let outgoing = adaptive(light: 0xDDEEDC, dark: 0x2D4B3B)
    static let warning = adaptive(light: 0xA03B23, dark: 0xFFB4A3)

    private static func adaptive(light: UInt32, dark: UInt32) -> Color {
        Color(nsColor: NSColor(name: nil) { appearance in
            let match = appearance.bestMatch(from: [.aqua, .darkAqua])
            return NSColor(hex: match == .darkAqua ? dark : light)
        })
    }
}

extension NSColor {
    fileprivate convenience init(hex: UInt32) {
        self.init(srgbRed: Double((hex >> 16) & 255) / 255,
                  green: Double((hex >> 8) & 255) / 255,
                  blue: Double(hex & 255) / 255, alpha: 1)
    }
}

extension Color {
    fileprivate init(hex: UInt32) { self.init(nsColor: NSColor(hex: hex)) }
}

extension Provider {
    var badgeColor: Color {
        switch self {
        case .whatsapp: Color(hex: 0x25D366)
        case .telegram: Color(hex: 0x186E95)
        case .discord: Color(hex: 0x5865F2)
        }
    }
}

struct ProviderMark: View {
    let provider: Provider
    var size: CGFloat = 24

    var body: some View {
        Group {
            switch provider {
            case .whatsapp:
                Image(nsImage: Self.whatsApp)
                    .resizable()
                    .aspectRatio(contentMode: .fit)
                    .frame(width: size * 0.74, height: size * 0.74)
            case .telegram:
                Image(systemName: "paperplane.fill")
                    .font(.system(size: size * 0.47, weight: .semibold))
                    .foregroundStyle(.white)
            case .discord:
                Image(nsImage: Self.discord)
                    .resizable()
                    .aspectRatio(contentMode: .fit)
                    .frame(width: size * 0.64, height: size * 0.64)
            }
        }
        .frame(width: size, height: size)
        .background(provider.badgeColor, in: Circle())
        .accessibilityHidden(true)
    }

    // WhatsApp glyph, Simple Icons v13.21.0 (CC0). Embedded for the standalone Swift executable.
    // https://github.com/simple-icons/simple-icons/blob/13.21.0/icons/whatsapp.svg
    private static let whatsApp: NSImage = {
        let svg = #"""
        <svg width="128" height="128" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path fill="white" d="M17.472 14.382c-.297-.149-1.758-.867-2.03-.967-.273-.099-.471-.148-.67.15-.197.297-.767.966-.94 1.164-.173.199-.347.223-.644.075-.297-.15-1.255-.463-2.39-1.475-.883-.788-1.48-1.761-1.653-2.059-.173-.297-.018-.458.13-.606.134-.133.298-.347.446-.52.149-.174.198-.298.298-.497.099-.198.05-.371-.025-.52-.075-.149-.669-1.612-.916-2.207-.242-.579-.487-.5-.669-.51-.173-.008-.371-.01-.57-.01-.198 0-.52.074-.792.372-.272.297-1.04 1.016-1.04 2.479 0 1.462 1.065 2.875 1.213 3.074.149.198 2.096 3.2 5.077 4.487.709.306 1.262.489 1.694.625.712.227 1.36.195 1.871.118.571-.085 1.758-.719 2.006-1.413.248-.694.248-1.289.173-1.413-.074-.124-.272-.198-.57-.347m-5.421 7.403h-.004a9.87 9.87 0 01-5.031-1.378l-.361-.214-3.741.982.998-3.648-.235-.374a9.86 9.86 0 01-1.51-5.26c.001-5.45 4.436-9.884 9.888-9.884 2.64 0 5.122 1.03 6.988 2.898a9.825 9.825 0 012.893 6.994c-.003 5.45-4.437 9.884-9.885 9.884m8.413-18.297A11.815 11.815 0 0012.05 0C5.495 0 .16 5.335.157 11.892c0 2.096.547 4.142 1.588 5.945L.057 24l6.305-1.654a11.882 11.882 0 005.683 1.448h.005c6.554 0 11.89-5.335 11.893-11.893a11.821 11.821 0 00-3.48-8.413Z"/></svg>
        """#
        return NSImage(data: Data(svg.utf8)) ?? NSImage()
    }()

    // Discord glyph, Simple Icons v13.21.0 (CC0).
    // https://github.com/simple-icons/simple-icons/blob/13.21.0/icons/discord.svg
    private static let discord: NSImage = {
        let svg = #"""
        <svg width="128" height="128" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path fill="white" d="M20.317 4.3698a19.7913 19.7913 0 00-4.8851-1.5152.0741.0741 0 00-.0785.0371c-.211.3753-.4447.8648-.6083 1.2495-1.8447-.2762-3.68-.2762-5.4868 0-.1636-.3933-.4058-.8742-.6177-1.2495a.077.077 0 00-.0785-.037 19.7363 19.7363 0 00-4.8852 1.515.0699.0699 0 00-.0321.0277C.5334 9.0458-.319 13.5799.0992 18.0578a.0824.0824 0 00.0312.0561c2.0528 1.5076 4.0413 2.4228 5.9929 3.0294a.0777.0777 0 00.0842-.0276c.4616-.6304.8731-1.2952 1.226-1.9942a.076.076 0 00-.0416-.1057c-.6528-.2476-1.2743-.5495-1.8722-.8923a.077.077 0 01-.0076-.1277c.1258-.0943.2517-.1923.3718-.2914a.0743.0743 0 01.0776-.0105c3.9278 1.7933 8.18 1.7933 12.0614 0a.0739.0739 0 01.0785.0095c.1202.099.246.1981.3728.2924a.077.077 0 01-.0066.1276 12.2986 12.2986 0 01-1.873.8914.0766.0766 0 00-.0407.1067c.3604.698.7719 1.3628 1.225 1.9932a.076.076 0 00.0842.0286c1.961-.6067 3.9495-1.5219 6.0023-3.0294a.077.077 0 00.0313-.0552c.5004-5.177-.8382-9.6739-3.5485-13.6604a.061.061 0 00-.0312-.0286zM8.02 15.3312c-1.1825 0-2.1569-1.0857-2.1569-2.419 0-1.3332.9555-2.4189 2.157-2.4189 1.2108 0 2.1757 1.0952 2.1568 2.419 0 1.3332-.9555 2.4189-2.1569 2.4189zm7.9748 0c-1.1825 0-2.1569-1.0857-2.1569-2.419 0-1.3332.9554-2.4189 2.1569-2.4189 1.2108 0 2.1757 1.0952 2.1568 2.419 0 1.3332-.946 2.4189-2.1568 2.4189Z"/></svg>
        """#
        return NSImage(data: Data(svg.utf8)) ?? NSImage()
    }()
}

struct Avatar: View {
    let name: String
    let size: CGFloat

    private static let swatches: [(background: UInt32, text: UInt32)] = [
        (0xD8E9DB, 0x275443), (0xEBDED3, 0x663B29), (0xDCE7F4, 0x284C78),
        (0xECE2F0, 0x613A6B), (0xF1E5C3, 0x655124), (0xD8ECEA, 0x2D5856),
    ]

    var body: some View {
        let initials = name.split(whereSeparator: { $0.isWhitespace }).prefix(2).compactMap(\.first)
        let hash = name.unicodeScalars.reduce(UInt(0)) { ($0 &* 31) &+ UInt($1.value) }
        let color = Self.swatches[Int(hash % UInt(Self.swatches.count))]
        Text(initials.isEmpty ? "?" : String(initials).uppercased())
            .font(.system(size: size * 0.33, weight: .semibold, design: .rounded))
            .foregroundStyle(Color(hex: color.text))
            .frame(width: size, height: size)
            .background(Color(hex: color.background), in: Circle())
            .accessibilityHidden(true)
    }
}

struct EmptyPanel: View {
    let symbol: String
    let title: String
    let message: String

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: symbol)
                .font(.system(size: 26, weight: .medium))
                .foregroundStyle(Theme.accent)
                .frame(width: 56, height: 56)
                .background(Theme.selection, in: RoundedRectangle(cornerRadius: 16))
                .accessibilityHidden(true)
            Text(title)
                .font(.system(size: 18, weight: .semibold))
                .foregroundStyle(Theme.primary)
            Text(message)
                .font(.system(size: 13))
                .foregroundStyle(Theme.secondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 250)
        }
        .padding(20)
        .accessibilityElement(children: .combine)
    }
}
