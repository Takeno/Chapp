import Foundation
import ImageIO
import SwiftUI
import UniformTypeIdentifiers

extension StickerDecoder {
    func readRaster(_ url: URL, format: RasterAnimation.Format) throws -> RasterAnimation {
        try Task.checkCancellation()
        guard url.isFileURL else { throw StickerDecoder.Invalid.archive }
        let file = try FileHandle(forReadingFrom: url)
        defer { try? file.close() }
        let data = try file.read(upToCount: format.byteLimit + 1) ?? Data()
        return try RasterAnimation(data: data, format: format)
    }
}

// Keep the image source off the main actor and decode one frame at a time.
actor RasterAnimation {
    enum Format {
        case webP, png, gif

        var type: UTType {
            switch self {
            case .webP: .webP
            case .png: .png
            case .gif: .gif
            }
        }

        var byteLimit: Int { self == .webP ? 2 << 20 : 8 << 20 }
        var maxSide: Int { self == .gif ? 2048 : 1024 }

        func delay(in properties: [CFString: Any]) -> Double? {
            let dictionaryKey: CFString
            let unclamped: CFString
            let clamped: CFString
            switch self {
            case .webP:
                dictionaryKey = kCGImagePropertyWebPDictionary
                unclamped = kCGImagePropertyWebPUnclampedDelayTime
                clamped = kCGImagePropertyWebPDelayTime
            case .png:
                dictionaryKey = kCGImagePropertyPNGDictionary
                unclamped = kCGImagePropertyAPNGUnclampedDelayTime
                clamped = kCGImagePropertyAPNGDelayTime
            case .gif:
                dictionaryKey = kCGImagePropertyGIFDictionary
                unclamped = kCGImagePropertyGIFUnclampedDelayTime
                clamped = kCGImagePropertyGIFDelayTime
            }
            guard let timing = properties[dictionaryKey] as? [CFString: Any] else { return nil }
            return (timing[unclamped] ?? timing[clamped]) as? Double
        }
    }

    private let source: CGImageSource
    private let format: Format
    nonisolated let count: Int
    nonisolated let first: CGImage

    init(data: Data, format: Format) throws {
        guard !data.isEmpty, data.count <= format.byteLimit,
              let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
              CGImageSourceGetType(source) as String? == format.type.identifier,
              CGImageSourceGetStatus(source) == .statusComplete,
              (1...600).contains(CGImageSourceGetCount(source)),
              let first = Self.image(source, at: 0, maxSide: format.maxSide) else {
            throw StickerDecoder.Invalid.animation
        }
        self.source = source
        self.format = format
        self.first = first
        count = CGImageSourceGetCount(source)
    }

    private static func image(_ source: CGImageSource, at index: Int, maxSide: Int) -> CGImage? {
        guard let info = CGImageSourceCopyPropertiesAtIndex(source, index, nil) as? [CFString: Any],
              let width = info[kCGImagePropertyPixelWidth] as? Int,
              let height = info[kCGImagePropertyPixelHeight] as? Int,
              (1...maxSide).contains(width), (1...maxSide).contains(height)
        else { return nil }
        return CGImageSourceCreateImageAtIndex(source, index, [
            kCGImageSourceShouldCache: false, kCGImageSourceShouldCacheImmediately: true
        ] as CFDictionary)
    }

    func frame(_ index: Int) -> (image: CGImage, delay: Duration)? {
        guard !Task.isCancelled, (0..<count).contains(index),
              let image = index == 0 ? first : Self.image(source, at: index, maxSide: format.maxSide)
        else { return nil }
        let properties = CGImageSourceCopyPropertiesAtIndex(source, index, nil) as? [CFString: Any]
        let delay = format.delay(in: properties ?? [:]) ?? 0.1
        let seconds = delay.isFinite ? min(10, max(1.0 / 60, delay)) : 0.1
        let milliseconds = Int((seconds * 1000).rounded())
        return (image, .milliseconds(milliseconds))
    }
}

struct RasterAnimationArtwork: View {
    let artwork: RasterAnimation
    let label: String
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.controlActiveState) private var windowState
    @State private var current: CGImage?

    private var playing: Bool { artwork.count > 1 && !reduceMotion && windowState != .inactive }

    var body: some View {
        Image(decorative: current ?? artwork.first, scale: 2)
            .resizable()
            .scaledToFit()
            .allowsHitTesting(false)
            .accessibilityLabel(label)
            .task(id: playing) {
                current = nil
                guard playing else { return }
                var index = 0
                while let frame = await artwork.frame(index), !Task.isCancelled {
                    current = frame.image
                    do { try await Task.sleep(for: frame.delay) } catch { return }
                    index = (index + 1) % artwork.count
                }
            }
    }
}
