import AppKit
import ImageIO
import UniformTypeIdentifiers

@MainActor
enum ComposerImagePaste {
    static func draft(from items: [NSPasteboardItem]?) throws -> MediaDraft? {
        guard let items, items.count == 1, let item = items.first else { return nil }
        if let fileURL = item.string(forType: .fileURL), let url = URL(string: fileURL), url.isFileURL {
            let type = (try? url.resourceValues(forKeys: [.contentTypeKey]).contentType)
                ?? UTType(filenameExtension: url.pathExtension)
            guard type?.conforms(to: .image) == true else { return nil }
            return try MediaDraft(url: url)
        }

        // Copied web images can include HTML and an RTFD attachment alongside the bitmap.
        guard !item.types.contains(.string), !item.types.contains(.rtf) else { return nil }
        let imageTypes = item.types.filter { UTType($0.rawValue)?.conforms(to: .image) == true }
        let preferredType = imageTypes.first { $0 == .png } ?? imageTypes.first { $0 != .tiff } ?? imageTypes.first
        guard let preferredType, let data = item.data(forType: preferredType) else { return nil }
        if preferredType != .tiff, data.count > MessageMedia.maxBytes { throw MediaError.size }
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              CGImageSourceGetStatusAtIndex(source, 0) == .statusComplete,
              let identifier = CGImageSourceGetType(source) as String?,
              let type = UTType(identifier), type.conforms(to: .image) else { throw MediaError.unavailable }

        if type == .tiff { return try MediaDraft(imageData: png(from: source), type: .png) }
        return try MediaDraft(imageData: data, type: type)
    }

    private static func png(from source: CGImageSource) throws -> Data {
        // Bound decoding work for compressed TIFF data before allocating a bitmap.
        let maxPixels = 32 << 20
        guard let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let width = properties[kCGImagePropertyPixelWidth] as? Int, width > 0,
              let height = properties[kCGImagePropertyPixelHeight] as? Int, height > 0,
              width <= maxPixels / height else { throw MediaError.size }
        let png = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(png, UTType.png.identifier as CFString, 1, nil)
        else { throw MediaError.unavailable }
        CGImageDestinationAddImageFromSource(destination, source, 0, nil)
        guard CGImageDestinationFinalize(destination) else { throw MediaError.unavailable }
        return png as Data
    }
}
