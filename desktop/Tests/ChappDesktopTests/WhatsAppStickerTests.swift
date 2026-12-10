@testable import ChappDesktop
import Foundation
import ImageIO
import Testing

struct WhatsAppStickerTests {
    @Test
    func distinguishesStickerFromPhotoAndDocument() throws {
        let data = Data(#"{"kind":"sticker","name":"sticker.webp","mime":"image/webp","size":0,"animated":true}"#.utf8)
        let sticker = try JSONDecoder().decode(MessageMedia.self, from: data)
        #expect(sticker.canDisplaySticker(on: .whatsapp))
        #expect(!sticker.canDisplaySticker(on: .telegram))
        #expect(sticker.label == "Sticker animato")
        for kind in [MessageMedia.Kind.image, .document] {
            let other = MessageMedia(kind: kind, name: "sticker.webp", mime: "image/webp", size: 120)
            #expect(!other.canDisplaySticker(on: .whatsapp))
        }
        let big = MessageMedia(kind: .sticker, name: "large.webp", mime: "image/webp",
                               size: 1 + Int64(RasterAnimation.Format.webP.byteLimit))
        #expect(!big.canDisplaySticker(on: .whatsapp))
        let vector = MessageMedia(kind: .sticker, name: "sticker.was", mime: "application/was", size: 123)
        #expect(vector.canDisplaySticker(on: .whatsapp))
    }

    @Test
    func readsWebPFramesWithNativeTiming() async throws {
        let still = try RasterAnimation(data: Self.single, format: .webP)
        #expect(still.count == 1)
        #expect(still.first.width == 32)
        let sticker = try RasterAnimation(data: Self.animated, format: .webP)
        #expect(sticker.count == 2)
        let first = try #require(await sticker.frame(0))
        let second = try #require(await sticker.frame(1))
        #expect(first.delay == .milliseconds(120))
        #expect(second.delay == .milliseconds(330))
        #expect(first.image.width == 32 && second.image.height == 32)
        #expect(await sticker.frame(2) == nil)
    }

    @Test
    func rejectsCorruptAndOversizedStickerFiles() {
        let oversized = Data(repeating: 0, count: RasterAnimation.Format.webP.byteLimit + 1)
        for bytes in [Data("not a WebP".utf8), Self.single.prefix(12), oversized] {
            #expect(throws: StickerDecoder.Invalid.self) { try RasterAnimation(data: bytes, format: .webP) }
        }
    }

    // Synthetic solid-color VP8 fixtures. The animation alternates red and blue.
    private static let single = Data(base64Encoded: "UklGRkYAAABXRUJQVlA4IDoAAAAQAwCdASogACAAAEcIhYWImYSIAgICdaoD+AP6AghZLpBw/v1u8//kb+PnRv/I4//8Sp7jieP//EaA")!
    private static let animated = Data(base64Encoded: "UklGRtgAAABXRUJQVlA4WAoAAAACAAAAHwAAHwAAQU5JTQYAAAAAAAAAAABBTk1GUgAAAAAAAAAAAB8AAB8AAHgAAAJWUDggOgAAABADAJ0BKiAAIAAARwiFhYiZhIgCAgJ1qgP4A/oCCFkukHD+/W7z/+Rv4+dG/8jj//xKnuOJ4//8RoBBTk1GUgAAAAAAAAAAAB8AAB8AAEoBAAJWUDggOgAAANACAJ0BKiAAIAAARwiFhYiZhIgCAgJ1qgP4AgghKZ5w/v9NEv/8SqfxKp/Eqn/xKp/9GH8MP4Yf3hA=")!
}
