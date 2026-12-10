import Foundation
import ImageIO
import SwiftUI
import UniformTypeIdentifiers

extension StickerDecoder {
    func readWebP(_ url: URL) throws -> WebPSticker {
        try Task.checkCancellation()
        let file = try FileHandle(forReadingFrom: url)
        defer { try? file.close() }
        return try WebPSticker(data: file.read(upToCount: WebPSticker.byteLimit + 1) ?? Data())
    }
}

// Keep the image source off the main actor and decode one frame at a time.
// ImageIO composites partial WebP frames, including transparency and disposal.
actor WebPSticker {
    static let byteLimit = 2 << 20
    private let source: CGImageSource
    nonisolated let count: Int
    nonisolated let first: CGImage

    init(data: Data) throws {
        guard !data.isEmpty, data.count <= Self.byteLimit,
              let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
              CGImageSourceGetType(source) as String? == UTType.webP.identifier,
              CGImageSourceGetStatus(source) == .statusComplete,
              (1...600).contains(CGImageSourceGetCount(source)),
              let first = Self.image(source, at: 0) else { throw StickerDecoder.Invalid.animation }
        self.source = source
        self.first = first
        count = CGImageSourceGetCount(source)
    }

    private static func image(_ source: CGImageSource, at index: Int) -> CGImage? {
        guard let info = CGImageSourceCopyPropertiesAtIndex(source, index, nil) as? [CFString: Any],
              let width = info[kCGImagePropertyPixelWidth] as? Int, (1...1024).contains(width),
              let height = info[kCGImagePropertyPixelHeight] as? Int, (1...1024).contains(height)
        else { return nil }
        return CGImageSourceCreateImageAtIndex(source, index, [
            kCGImageSourceShouldCache: false, kCGImageSourceShouldCacheImmediately: true
        ] as CFDictionary)
    }

    func frame(_ index: Int) -> (image: CGImage, delay: Duration)? {
        guard !Task.isCancelled, (0..<count).contains(index),
              let image = index == 0 ? first : Self.image(source, at: index) else { return nil }
        let properties = CGImageSourceCopyPropertiesAtIndex(source, index, nil) as? [CFString: Any]
        let webP = properties?[kCGImagePropertyWebPDictionary] as? [CFString: Any]
        let delay = (webP?[kCGImagePropertyWebPUnclampedDelayTime] ?? webP?[kCGImagePropertyWebPDelayTime]) as? Double ?? 0.1
        let milliseconds = Int((min(10, max(1.0 / 60, delay)) * 1000).rounded())
        return (image, .milliseconds(milliseconds))
    }
}

struct WebPStickerArtwork: View {
    let sticker: WebPSticker
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.controlActiveState) private var windowState
    @State private var current: CGImage?

    private var playing: Bool { sticker.count > 1 && !reduceMotion && windowState != .inactive }

    var body: some View {
        Image(decorative: current ?? sticker.first, scale: 2)
            .resizable()
            .scaledToFit()
            .allowsHitTesting(false)
            .accessibilityLabel(sticker.count > 1 ? "Sticker animato WhatsApp" : "Sticker WhatsApp")
            .task(id: playing) {
                current = nil
                guard playing else { return }
                var index = 0
                while let frame = await sticker.frame(index), !Task.isCancelled {
                    current = frame.image
                    do { try await Task.sleep(for: frame.delay) } catch { return }
                    index = (index + 1) % sticker.count
                }
            }
    }
}
