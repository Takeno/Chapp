@testable import ChappDesktop
import CZlib
import Foundation
import Testing

struct StickerTests {
    @Test
    func detectsTelegramStickersWithoutOpeningArbitraryGzipFiles() {
        let sticker = MessageMedia(kind: .document, name: "document", mime: "application/x-tgsticker", size: 65536)
        #expect(sticker.canDisplaySticker(on: .telegram))
        #expect(!sticker.canDisplaySticker(on: .whatsapp))
        #expect(sticker.label == "Sticker animato")
        let old = MessageMedia(kind: .document, name: "Saluto.TGS", mime: "application/gzip", size: 100)
        #expect(old.canDisplaySticker(on: .telegram))
        let archive = MessageMedia(kind: .document, name: "backup.gz", mime: "application/gzip", size: 100)
        #expect(!archive.canDisplaySticker(on: .telegram))
        let big = MessageMedia(kind: .document, name: "large.tgs", mime: "application/x-tgsticker", size: 65537)
        #expect(!big.canDisplaySticker(on: .telegram))
    }

    @Test
    func createsNativeAnimationFromGzipAndRejectsCorruptData() throws {
        let bytes = try gzip(Data(Self.fixture.utf8))
        let animation = try StickerDecoder.decode(bytes)
        #expect(animation.framerate == 60)
        #expect(animation.endFrame - animation.startFrame == 120)
        #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decode(bytes.dropLast()) }
        #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decode(bytes + bytes) }
        var damaged = bytes
        damaged[bytes.count - 8] ^= 0xff
        #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decode(damaged) }
        let bomb = try gzip(Data(repeating: 0, count: (4 << 20) + 1))
        #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decompress(bomb) }
    }

    @Test
    func decodedWhatsAppVectorsUseTheirOwnTimingLimits() throws {
        let data = Data(Self.fixture.replacingOccurrences(of: #""op":120"#, with: #""op":300"#).utf8)
        let animation = try StickerDecoder.decode(data, provider: .whatsapp)
        #expect(animation.endFrame == 300)
        let tgs = try gzip(data)
        #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decode(tgs) }
    }

    @Test
    func decodesDiscordLottieButRefusesExternalAssets() throws {
        let animation = try StickerDecoder.decode(Data(Self.fixture.utf8), provider: .discord)
        #expect(animation.endFrame == 120)
        let remote = Self.fixture.replacingOccurrences(
            of: #""assets":[]"#, with: #""assets":[{"id":"a","u":"https://example.test/","p":"image.png"}]"#
        )
        #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decode(Data(remote.utf8), provider: .discord) }
    }

    @Test
    func refusesExternalAssetsAndRecursiveCompositions() throws {
        for replacement in [#"[{"id":"a","p":"file.png"}]"#, #"[{"id":"a","layers":[{"ty":0,"refId":"a"}]}]"#] {
            let doc = Self.fixture.replacingOccurrences(of: #""assets":[]"#, with: #""assets":"# + replacement)
                .replacingOccurrences(of: #""ty":4"#, with: #""ty":0,"refId":"a""#)
            let bytes = try gzip(Data(doc.utf8))
            #expect(throws: StickerDecoder.Invalid.self) { try StickerDecoder.decode(bytes) }
        }
    }

    private static let fixture = #"""
    {"v":"5.7.4","tgs":1,"w":512,"h":512,"fr":60,"ip":0,"op":120,"assets":[],
     "layers":[{"ty":4,"ind":1,"nm":"Circle","ip":0,"op":120,"st":0,"sr":1,
      "ks":{"o":{"k":100},"p":{"k":[256,256]},"a":{"k":[0,0]},"s":{"k":[100,100]},"r":{"k":0}},
      "shapes":[{"ty":"el","nm":"Disk","s":{"k":[100,100]},"p":{"k":[0,0]},"d":1},
                {"ty":"fl","nm":"Fill","c":{"k":[0,1,0,1]},"o":{"k":100},"r":1}]}]}
    """#

    private func gzip(_ input: Data) throws -> Data {
        var stream = z_stream()
        guard deflateInit2_(&stream, Z_DEFAULT_COMPRESSION, Z_DEFLATED, MAX_WBITS + 16, 8,
                            Z_DEFAULT_STRATEGY, ZLIB_VERSION, Int32(MemoryLayout<z_stream>.size)) == Z_OK
        else { throw StickerDecoder.Invalid.archive }
        defer { deflateEnd(&stream) }
        var buffer = [UInt8](repeating: 0, count: 65536)
        let status = input.withUnsafeBytes { bytes in
            stream.next_in = UnsafeMutablePointer(mutating: bytes.bindMemory(to: Bytef.self).baseAddress)
            stream.avail_in = uInt(bytes.count)
            return buffer.withUnsafeMutableBufferPointer { output in
                stream.next_out = output.baseAddress
                stream.avail_out = uInt(output.count)
                return deflate(&stream, Z_FINISH)
            }
        }
        try #require(status == Z_STREAM_END)
        return Data(buffer.prefix(Int(stream.total_out)))
    }
}
