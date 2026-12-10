import Foundation
import ImageIO
import UniformTypeIdentifiers

struct MessageMedia: Decodable, Hashable {
    enum Kind: String, Decodable { case image, video, audio, document, sticker }

    let kind: Kind
    let name: String
    let mime: String
    let size: Int64
    var version: String?
    var animated: Bool?

    static let maxBytes: Int64 = 32 << 20

    var label: String {
        switch kind {
        case .image: mime == "image/gif" ? "GIF" : "Foto"
        case .sticker: animated == true ? "Sticker animato" : "Sticker"
        case .video: "Video"
        case .audio: "Audio"
        case .document: isTGS ? "Sticker animato" : (name.isEmpty ? "Documento" : name)
        }
    }

    var icon: String {
        switch kind {
        case .image: "photo"
        case .sticker: "face.smiling"
        case .video: "play.rectangle"
        case .audio: "waveform"
        case .document: mime == "application/pdf" ? "doc.richtext" : "doc"
        }
    }

    var sizeLabel: String {
        guard size > 0 else { return "" }
        return ByteCountFormatter.string(fromByteCount: size, countStyle: .file)
    }

    var isImage: Bool { kind == .image || mime == "image/gif" }
    var canAutoPreview: Bool { isImage && size > 0 && size <= 8 << 20 }
}

struct MediaDraft: Identifiable {
    private enum Source {
        case file(URL)
        case imageData(Data)
    }

    let id = UUID()
    let media: MessageMedia
    private let source: Source

    var url: URL? {
        if case .file(let url) = source { return url }
        return nil
    }

    init(url: URL) throws {
        guard url.isFileURL else { throw MediaError.invalid }
        var url = url
        url.removeAllCachedResourceValues()
        let values = try url.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
        guard values.isRegularFile == true, values.isSymbolicLink != true else { throw MediaError.invalid }
        let size = Int64(values.fileSize ?? 0)
        guard size > 0 && size <= MessageMedia.maxBytes else { throw MediaError.size }
        let type = (try? url.resourceValues(forKeys: [.contentTypeKey]).contentType)
            ?? UTType(filenameExtension: url.pathExtension) ?? .data
        let kind: MessageMedia.Kind = type.conforms(to: .image) ? .image :
            type.conforms(to: .movie) ? .video : type.conforms(to: .audio) ? .audio : .document
        source = .file(url)
        media = MessageMedia(kind: kind, name: url.lastPathComponent,
                             mime: type.preferredMIMEType ?? "application/octet-stream", size: size)
    }

    init(imageData: Data, type: UTType) throws {
        guard type.conforms(to: .image), let ext = type.preferredFilenameExtension,
              let mime = type.preferredMIMEType else { throw MediaError.unavailable }
        let size = Int64(imageData.count)
        guard size > 0 && size <= MessageMedia.maxBytes else { throw MediaError.size }
        source = .imageData(imageData)
        media = MessageMedia(kind: .image, name: "Immagine incollata.\(ext)", mime: mime, size: size)
    }

    func thumbnail(pixels: Int = 100) -> CGImage? {
        switch source {
        case .file(let url): MediaTransfer.thumbnail(at: url, pixels: pixels)
        case .imageData(let data): MediaTransfer.thumbnail(from: data, pixels: pixels)
        }
    }

    // Keep file contents out of the JSON bridge and the main actor.
    func stage(at destination: URL) throws {
        let output = try FileHandle(forWritingTo: destination)
        defer { try? output.close() }
        switch source {
        case .imageData(let data):
            try Task.checkCancellation()
            try output.write(contentsOf: data)
        case .file(let url):
            let input = try FileHandle(forReadingFrom: url)
            defer { try? input.close() }
            var copied: Int64 = 0
            while let data = try input.read(upToCount: 256 * 1024), !data.isEmpty {
                try Task.checkCancellation()
                copied += Int64(data.count)
                guard copied <= media.size else { throw MediaError.changed }
                try output.write(contentsOf: data)
            }
            guard copied == media.size else { throw MediaError.changed }
        }
    }
}

enum MediaError: LocalizedError {
    case size, invalid, changed, unavailable

    var errorDescription: String? {
        switch self {
        case .size: "Scegli un file non vuoto fino a 32 MiB."
        case .invalid: "Seleziona un file locale."
        case .changed: "Il file è cambiato. Selezionalo di nuovo."
        case .unavailable: "Allegato non disponibile."
        }
    }
}

@MainActor
final class MediaTransfer {
    private struct FileReply: Decodable {
        let path: String
        let stickerPath: String?
        let uploadID: String?
    }

    private struct Key: Hashable {
        let chat: ChatKey
        let messageID: String
        let version: String?
    }

    private let bridge: EngineBridge
    private var pending: [Key: Task<FileReply, Error>] = [:]

    init(bridge: EngineBridge) { self.bridge = bridge }

    func send(_ draft: MediaDraft, caption: String, chat: ChatKey, replyTo: String?) async throws {
        let stage = try await bridge.request("prepareMedia", chat: chat, as: FileReply.self)
        guard let token = stage.uploadID, !token.isEmpty else { throw MediaError.unavailable }
        let destination = URL(fileURLWithPath: stage.path)
        defer { try? FileManager.default.removeItem(at: destination) }
        try await Task.detached(priority: .userInitiated) { try draft.stage(at: destination) }.value
        _ = try await bridge.request("sendMedia", chat: chat, text: caption, replyToID: replyTo,
                                     uploadID: token, fileName: draft.media.name, as: EmptyResult.self)
    }

    func file(chat: ChatKey, messageID: String, media: MessageMedia, stickerPreview: Bool = false) async throws -> URL {
        try Task.checkCancellation()
        guard media.size <= MessageMedia.maxBytes else { throw MediaError.size }
        let key = Key(chat: chat, messageID: messageID, version: media.version)
        let file: FileReply
        if let download = pending[key] {
            file = try await download.value
        } else {
            let download = Task {
                try await bridge.request("media", chat: chat, messageID: messageID, as: FileReply.self)
            }
            pending[key] = download
            defer { pending[key] = nil }
            file = try await download.value
        }
        return URL(fileURLWithPath: stickerPreview ? file.stickerPath ?? file.path : file.path)
    }

    nonisolated static func thumbnail(at url: URL, pixels: Int = 560) -> CGImage? {
        let source = CGImageSourceCreateWithURL(url as CFURL, [kCGImageSourceShouldCache: false] as CFDictionary)
        return thumbnail(source, pixels: pixels)
    }

    nonisolated static func thumbnail(from data: Data, pixels: Int) -> CGImage? {
        let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary)
        return thumbnail(source, pixels: pixels)
    }

    private nonisolated static func thumbnail(_ source: CGImageSource?, pixels: Int) -> CGImage? {
        guard let source else { return nil }
        return CGImageSourceCreateThumbnailAtIndex(source, 0, [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: pixels,
            kCGImageSourceShouldCacheImmediately: true
        ] as CFDictionary)
    }
}
