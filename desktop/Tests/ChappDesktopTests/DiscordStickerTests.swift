@testable import ChappDesktop
import Foundation
import ImageIO
import Testing

struct DiscordStickerTests {
    @Test
    func recognizesOnlySupportedDiscordStickerFormats() {
        for mime in ["image/png", "image/apng", "image/gif", "application/json"] {
            #expect(MessageMedia(kind: .sticker, name: "sticker", mime: mime, size: 0)
                .canDisplaySticker(on: .discord))
            #expect(!MessageMedia(kind: .document, name: "document", mime: mime, size: 100)
                .canDisplaySticker(on: .discord))
        }
        #expect(!MessageMedia(kind: .sticker, name: "sticker", mime: "image/svg+xml", size: 100)
            .canDisplaySticker(on: .discord))
    }

    @Test
    func rendersStaticPNGAndCompositedAPNGAndGIFFrames() async throws {
        let png = try RasterAnimation(data: Self.png, format: .png)
        #expect(png.count == 1)
        #expect(png.first.width == 2 && png.first.height == 2)

        for (data, format) in [(Self.apng, RasterAnimation.Format.png), (Self.gif, .gif)] {
            let animation = try RasterAnimation(data: data, format: format)
            #expect(animation.count == 2)
            let first = try #require(await animation.frame(0))
            let second = try #require(await animation.frame(1))
            #expect(first.delay == .milliseconds(120))
            #expect(second.delay == .milliseconds(330))
            // Both fixtures encode their second frame as a partial update.
            #expect(second.image.width == 2 && second.image.height == 2)
        }
    }

    @Test
    func rejectsMismatchedAndTruncatedRasterData() {
        #expect(throws: StickerDecoder.Invalid.self) { try RasterAnimation(data: Self.png, format: .gif) }
        #expect(throws: StickerDecoder.Invalid.self) { try RasterAnimation(data: Self.apng.prefix(30), format: .png) }
        #expect(throws: StickerDecoder.Invalid.self) { try RasterAnimation(data: Self.gif.prefix(16), format: .gif) }
    }

    // Two-by-two synthetic images. The animations update one pixel in their second frame.
    private static let png = Data(base64Encoded: "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGP4z8DwH4QZYAwAR8oH+WdZbrcAAAAASUVORK5CYII=")!
    private static let apng = Data(base64Encoded: "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAACGFjVEwAAAACAAAAAPONk3AAAAAaZmNUTAAAAAAAAAACAAAAAgAAAAAAAAAAAAwAZAAAUo3+mwAAABFJREFUeJxj+M/A8B+EGWAMAEfKB/lnWW63AAAAGmZjVEwAAAABAAAAAQAAAAEAAAABAAAAAAAhAGQAAIMKzOoAAAARZmRBVAAAAAJ4nGNgYPj/HwADAgH/9Xul1wAAAABJRU5ErkJggg==")!
    private static let gif = Data(base64Encoded: "R0lGODlhAgACAIAAAP8AAAAA/yH5BAQMAAAALAAAAAACAAIAAAIEBEEQBQAh+QQEIQAAACwBAAAAAQABAAACAkwBADs=")!
}
