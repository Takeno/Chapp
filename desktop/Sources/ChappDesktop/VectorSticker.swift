import CZlib
import Foundation
import Lottie
import SwiftUI

extension MessageMedia {
    var isTGS: Bool {
        kind == .document && (mime.lowercased() == "application/x-tgsticker" || name.lowercased().hasSuffix(".tgs"))
    }

    func canDisplaySticker(on provider: Provider) -> Bool {
        switch provider {
        case .telegram: isTGS && size > 0 && size <= StickerDecoder.maxCompressedBytes
        case .whatsapp: kind == .sticker && (mime == "image/webp" || mime == "application/was")
            && size >= 0 && size <= WebPSticker.byteLimit
        case .discord: false
        }
    }
}

// Serial decoding keeps a screen full of new stickers from expanding concurrently.
// Neither the compressed data nor the animation model is held in a global cache.
actor StickerDecoder {
    static let shared = StickerDecoder()
    static let maxCompressedBytes = 64 * 1024
    private static let maxJSONBytes = 4 * 1024 * 1024

    enum Invalid: Error { case archive, animation }

    func read(_ url: URL, provider: Provider = .telegram) throws -> LottieAnimation {
        try Task.checkCancellation()
        let file = try FileHandle(forReadingFrom: url)
        defer { try? file.close() }
        let limit = provider == .telegram ? Self.maxCompressedBytes : Self.maxJSONBytes
        let bytes = try file.read(upToCount: limit + 1) ?? Data()
        return try Self.decode(bytes, provider: provider)
    }

    static func decode(_ data: Data, provider: Provider = .telegram) throws -> LottieAnimation {
        guard data.count <= maxJSONBytes else { throw Invalid.archive }
        let json = provider == .telegram ? try decompress(data) : data
        let maxSide = provider == .telegram ? 512 : 1024
        let seconds: Double = provider == .telegram ? 3 : 10
        guard let document = try JSONSerialization.jsonObject(with: json) as? [String: Any],
              let width = document["w"] as? Int, let height = document["h"] as? Int,
              (1...maxSide).contains(width), (1...maxSide).contains(height),
              let rate = document["fr"] as? Double, (1...60).contains(rate),
              let start = document["ip"] as? Double, let end = document["op"] as? Double,
              start >= 0, start < end, end - start <= rate * seconds,
              let layers = document["layers"] as? [[String: Any]], !layers.isEmpty
        else { throw Invalid.animation }

        // Render vectors only. Reject external images, recursive compositions
        // and excessive expansion of shared layer trees before creating any views.
        var compositions: [String: [[String: Any]]] = [:]
        for asset in document["assets"] as? [[String: Any]] ?? [] {
            guard let id = asset["id"] as? String, compositions[id] == nil,
                  let children = asset["layers"] as? [[String: Any]], asset["p"] == nil
            else { throw Invalid.animation }
            compositions[id] = children
        }
        var remaining = 2048
        func validate(_ layers: [[String: Any]], depth: Int) throws {
            remaining -= layers.count
            guard remaining >= 0, depth < 32 else { throw Invalid.animation }
            var parents: [Int: Int] = [:]
            for layer in layers {
                guard let type = layer["ty"] as? Int, [0, 1, 3, 4].contains(type) else { throw Invalid.animation }
                if let index = layer["ind"] as? Int, let parent = layer["parent"] as? Int {
                    parents[index] = parent
                }
                if type == 0 {
                    guard let ref = layer["refId"] as? String, let children = compositions[ref] else { throw Invalid.animation }
                    try validate(children, depth: depth + 1)
                }
            }
            for index in parents.keys {
                var seen = Set<Int>()
                var child = index
                while let parent = parents[child] {
                    guard seen.insert(child).inserted, seen.count <= 128 else { throw Invalid.animation }
                    child = parent
                }
            }
        }
        try validate(layers, depth: 0)
        return try LottieAnimation(dictionary: document)
    }

    // The gzip wrapper verifies the header, CRC and length. Accept a single member.
    static func decompress(_ data: Data) throws -> Data {
        guard !data.isEmpty, data.count <= maxCompressedBytes else { throw Invalid.archive }
        var stream = z_stream()
        guard inflateInit2_(&stream, MAX_WBITS + 16, ZLIB_VERSION, Int32(MemoryLayout<z_stream>.size)) == Z_OK
        else { throw Invalid.archive }
        defer { inflateEnd(&stream) }

        return try data.withUnsafeBytes { bytes in
            stream.next_in = UnsafeMutablePointer(mutating: bytes.bindMemory(to: Bytef.self).baseAddress)
            stream.avail_in = uInt(bytes.count)
            var result = Data()
            var chunk = [UInt8](repeating: 0, count: 32 * 1024)
            while true {
                let status = chunk.withUnsafeMutableBufferPointer { buffer in
                    stream.next_out = buffer.baseAddress
                    stream.avail_out = uInt(buffer.count)
                    return inflate(&stream, Z_NO_FLUSH)
                }
                let count = chunk.count - Int(stream.avail_out)
                guard result.count + count <= maxJSONBytes else { throw Invalid.archive }
                result.append(contentsOf: chunk.prefix(count))
                if status == Z_STREAM_END && stream.avail_in == 0 { return result }
                guard status == Z_OK, count > 0 else { throw Invalid.archive }
            }
        }
    }
}

struct StickerArtwork: View {
    let animation: LottieAnimation
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.controlActiveState) private var windowState

    var body: some View {
        LottieView(animation: animation)
            .resizable()
            .playbackMode(reduceMotion ? .paused(at: .progress(0.5)) :
                windowState == .inactive ? .paused(at: .currentFrame) :
                .playing(.fromProgress(nil, toProgress: 1, loopMode: .loop)))
            .windowBackgroundBehavior(.pauseAndRestore)
            .scaledToFit()
            .allowsHitTesting(false)
            .accessibilityLabel("Sticker animato")
    }
}
