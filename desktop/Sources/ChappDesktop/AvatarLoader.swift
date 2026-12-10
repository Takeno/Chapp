import Foundation
import ImageIO

@MainActor
final class AvatarLoader {
    private struct Reply: Decodable {
        let image: String?
    }

    private let bridge: EngineBridge
    private let cache = NSCache<NSString, CGImage>()
    private var pending: [ChatKey: Task<CGImage?, Error>] = [:]

    init(bridge: EngineBridge) {
        self.bridge = bridge
        cache.countLimit = 96
        cache.totalCostLimit = 4 * 1024 * 1024
    }

    func cachedImage(for peer: ChatKey) -> CGImage? {
        cache.object(forKey: cacheKey(for: peer))
    }

    func image(for peer: ChatKey) async throws -> CGImage? {
        try Task.checkCancellation()
        if let cached = cachedImage(for: peer) { return cached }
        if let request = pending[peer] { return try await request.value }

        let request = Task<CGImage?, Error> {
            let reply = try await bridge.request("avatar", chat: peer, as: Reply.self)
            guard let encoded = reply.image else { return nil }
            let thumbnail = await Task.detached(priority: .utility) { Self.downsample(encoded) }.value
            if let thumbnail {
                cache.setObject(thumbnail, forKey: cacheKey(for: peer), cost: thumbnail.bytesPerRow * thumbnail.height)
            }
            return thumbnail
        }
        pending[peer] = request
        defer { pending[peer] = nil }
        return try await request.value
    }

    private func cacheKey(for peer: ChatKey) -> NSString {
        "\(peer.provider.rawValue)/\(peer.rawID)" as NSString
    }

    nonisolated private static func downsample(_ encoded: String) -> CGImage? {
        guard encoded.utf8.count <= 2 * 1024 * 1024, let data = Data(base64Encoded: encoded),
              let image = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary)
        else { return nil }

        return CGImageSourceCreateThumbnailAtIndex(image, 0, [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceThumbnailMaxPixelSize: 96,
        ] as CFDictionary)
    }
}
