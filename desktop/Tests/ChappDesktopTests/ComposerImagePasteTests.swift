@testable import ChappDesktop
import AppKit
import ImageIO
import Testing
import UniformTypeIdentifiers

@MainActor
struct ComposerImagePasteTests {
    @Test
    func plainTextUsesNativePaste() throws {
        let item = NSPasteboardItem()
        #expect(item.setString("Testo copiato", forType: .string))
        #expect(try ComposerImagePaste.draft(from: [item]) == nil)
        #expect(item.setData(try Self.imageData(as: .png), forType: .png))
        #expect(try ComposerImagePaste.draft(from: [item]) == nil)
    }

    @Test
    func pngIsPreservedAndTiffIsConvertedToPng() throws {
        let item = NSPasteboardItem()
        let png = try Self.imageData(as: .png)
        let tiff = try Self.imageData(as: .tiff)
        let output = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: output) }
        try Data().write(to: output)

        #expect(item.setData(png, forType: .png))
        #expect(item.setData(tiff, forType: .tiff))
        let first = try #require(try ComposerImagePaste.draft(from: [item]))
        #expect(first.media.kind == .image)
        #expect(first.media.mime == "image/png")
        #expect(first.url == nil)
        #expect(first.thumbnail()?.width == 2)
        try first.stage(at: output)
        #expect(try Data(contentsOf: output) == png)

        let tiffItem = NSPasteboardItem()
        #expect(tiffItem.setData(tiff, forType: .tiff))
        #expect(tiffItem.setString("<img>", forType: .html))
        let second = try #require(try ComposerImagePaste.draft(from: [tiffItem]))
        #expect(second.media.mime == "image/png")
        #expect(second.url == nil)
        try Data().write(to: output)
        try second.stage(at: output)
        let source = try #require(CGImageSourceCreateWithURL(output as CFURL, nil))
        #expect(CGImageSourceGetType(source) as String? == UTType.png.identifier)
        #expect(second.thumbnail()?.width == 2)
    }

    @Test
    func copiedImageFileKeepsItsOriginalPath() throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let image = directory.appendingPathComponent("Foto.png")
        let text = directory.appendingPathComponent("Note.txt")
        let bytes = try Self.imageData(as: .png)
        try bytes.write(to: image)
        try Data("testo".utf8).write(to: text)

        let imageItem = NSPasteboardItem()
        #expect(imageItem.setString(image.absoluteString, forType: .fileURL))
        #expect(try ComposerImagePaste.draft(from: [imageItem])?.url == image)
        #expect(try Data(contentsOf: image) == bytes)

        let textItem = NSPasteboardItem()
        #expect(textItem.setString(text.absoluteString, forType: .fileURL))
        #expect(try ComposerImagePaste.draft(from: [textItem]) == nil)
        #expect(try ComposerImagePaste.draft(from: [imageItem, textItem]) == nil)
    }

    static func imageData(as type: NSBitmapImageRep.FileType) throws -> Data {
        let bitmap = try #require(NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 2, pixelsHigh: 1,
                                                   bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
                                                   isPlanar: false, colorSpaceName: .deviceRGB,
                                                   bytesPerRow: 0, bitsPerPixel: 0))
        bitmap.setColor(NSColor(deviceRed: 1, green: 0, blue: 0, alpha: 1), atX: 0, y: 0)
        bitmap.setColor(NSColor(deviceRed: 0, green: 0, blue: 1, alpha: 1), atX: 1, y: 0)
        return try #require(bitmap.representation(using: type, properties: [:]))
    }
}
