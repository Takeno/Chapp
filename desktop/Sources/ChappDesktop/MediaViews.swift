import AppKit
import Lottie
import SwiftUI
import UniformTypeIdentifiers

struct AttachButton: View {
    let onPick: (URL) -> Void

    var body: some View {
        Button {
            guard let window = NSApp.keyWindow else { return }
            let panel = NSOpenPanel()
            panel.prompt = "Allega"
            panel.message = "Scegli una foto, un video, un audio o un documento fino a 32 MiB."
            panel.canChooseDirectories = false
            panel.allowsMultipleSelection = false
            panel.beginSheetModal(for: window) { response in
                if response == .OK, let url = panel.url { onPick(url) }
            }
        } label: {
            Image(systemName: "paperclip")
                .font(.system(size: 16, weight: .medium))
                .foregroundStyle(Theme.secondary)
                .frame(width: 31, height: 35)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help("Allega un file (⌘U)")
        .keyboardShortcut("u", modifiers: .command)
        .accessibilityLabel("Allega un file")
    }
}

struct AttachmentDraftView: View {
    let draft: MediaDraft
    let sending: Bool
    let provider: Provider
    let hasCaption: Bool
    let remove: () -> Void
    @State private var thumbnail: CGImage?
    @State private var animation: LottieAnimation?

    private var description: String {
        if sending { return "Invio in corso…" }
        if animation != nil {
            return hasCaption ? "Con didascalia verrà inviato come documento" : "Sticker animato"
        }
        return draft.media.sizeLabel
    }

    var body: some View {
        HStack(spacing: 10) {
            Group {
                if let animation {
                    StickerArtwork(animation: animation)
                } else if let thumbnail {
                    Image(decorative: thumbnail, scale: 2).resizable().scaledToFill()
                } else {
                    Image(systemName: draft.media.icon).font(.system(size: 20)).foregroundStyle(Theme.accent)
                }
            }
            .frame(width: 40, height: 40)
            .background(Theme.input)
            .clipShape(RoundedRectangle(cornerRadius: 7))
            VStack(alignment: .leading, spacing: 3) {
                Text(draft.media.name).font(.system(size: 13, weight: .medium)).lineLimit(1).truncationMode(.middle)
                Text(description)
                    .font(.system(size: 11)).foregroundStyle(Theme.secondary)
            }
            Spacer(minLength: 6)
            Button(action: remove) {
                Image(systemName: "xmark").frame(width: 26, height: 26).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(sending)
            .help("Rimuovi allegato")
            .accessibilityLabel("Rimuovi allegato")
        }
        .padding(8)
        .background(Theme.selection, in: RoundedRectangle(cornerRadius: 10))
        .task(id: draft.id) {
            thumbnail = nil
            animation = nil
            if draft.media.canDisplaySticker(on: provider), let url = draft.url {
                let sticker = try? await StickerDecoder.shared.read(url)
                if !Task.isCancelled { animation = sticker }
                return
            }
            guard draft.media.isImage else { return }
            let image = await Task.detached { [draft] in draft.thumbnail() }.value
            if !Task.isCancelled { thumbnail = image }
        }
    }
}

struct MediaBubble: View {
    let chat: ChatKey
    let messageID: String
    let media: MessageMedia
    let transfer: MediaTransfer
    let viewportHeight: CGFloat
    let preview: (URL) -> Void

    @State private var visible = false
    @State private var image: CGImage?
    @State private var animation: LottieAnimation?
    @State private var raster: RasterAnimation?
    @State private var unsupportedSticker = false
    @State private var activeLoads = 0
    @State private var failure: String?

    private var tooLarge: Bool { media.size > MessageMedia.maxBytes }
    private var loading: Bool { activeLoads > 0 }
    private var showSticker: Bool { media.canDisplaySticker(on: chat.provider) && !unsupportedSticker }
    private var detail: String {
        if tooLarge { return "Oltre il limite di 32 MiB" }
        if let failure { return failure }
        if loading { return "Caricamento…" }
        return [media.label == media.name ? "" : media.label, media.sizeLabel]
            .filter { !$0.isEmpty }.joined(separator: " · ")
    }

    var body: some View {
        Group {
            if showSticker { sticker }
            else { attachment }
        }
        .onGeometryChange(for: Bool.self) { geometry in
            let frame = geometry.frame(in: .named("thread-viewport"))
            return frame.maxY >= 0 && frame.minY <= viewportHeight
        } action: { visible = $0 }
        .task(id: visible) {
            guard visible else { image = nil; animation = nil; raster = nil; return }
            guard showSticker || media.canAutoPreview, failure == nil else { return }
            do { try await Task.sleep(for: .milliseconds(160)) } catch { return }
            await load(.thumbnail)
        }
    }

    private var sticker: some View {
        ZStack {
            if let raster {
                RasterAnimationArtwork(artwork: raster, label: raster.count > 1 ? "Sticker animato" : "Sticker")
            } else if let animation {
                StickerArtwork(animation: animation)
            } else if let failure {
                Button { request(.thumbnail) } label: {
                    VStack(spacing: 8) {
                        Image(systemName: "arrow.clockwise")
                        Text(failure).font(.caption).multilineTextAlignment(.center)
                    }
                }
                .buttonStyle(.plain)
            } else if visible {
                ProgressView().controlSize(.small)
            }
        }
        .frame(width: 168, height: 168)
        .overlay(alignment: .bottomTrailing) {
            Button { request(.save) } label: {
                Image(systemName: "arrow.down.to.line")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.secondary)
                    .frame(width: 26, height: 26)
                    .background(Theme.paper.opacity(0.8), in: Circle())
            }
            .disabled(loading)
            .buttonStyle(.plain)
            .help("Salva sticker con nome…")
            .accessibilityLabel("Salva sticker con nome")
        }
    }

    private var attachment: some View {
        VStack(alignment: .leading, spacing: 5) {
            if media.isImage && !tooLarge {
                Button { request(.preview) } label: {
                    ZStack {
                        Theme.paper.opacity(0.55)
                        if let raster {
                            RasterAnimationArtwork(artwork: raster, label: "GIF")
                        } else if let image {
                            Image(decorative: image, scale: 2).resizable().scaledToFit()
                        } else if loading {
                            ProgressView().controlSize(.small)
                        } else {
                            Image(systemName: failure == nil ? "photo" : "arrow.clockwise")
                                .font(.system(size: 24)).foregroundStyle(Theme.accent)
                        }
                    }
                    .frame(width: 252, height: 168)
                    .clipShape(RoundedRectangle(cornerRadius: 8))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(media.mime == "image/gif" ? "Apri GIF in anteprima" : "Apri foto in anteprima")
                .disabled(loading)
            }
            HStack(spacing: 6) {
                Button { request(.preview) } label: {
                    HStack(spacing: 8) {
                        if !media.isImage || tooLarge {
                            if loading { ProgressView().controlSize(.small).frame(width: 30) }
                            else {
                                Image(systemName: media.icon).font(.system(size: 21))
                                    .frame(width: 30).foregroundStyle(Theme.accent)
                            }
                        }
                        VStack(alignment: .leading, spacing: 2) {
                            Text(media.name).font(.system(size: 12, weight: .semibold)).lineLimit(1).truncationMode(.middle)
                            Text(detail).font(.system(size: 11))
                                .foregroundStyle(failure == nil ? Theme.secondary : Theme.warning).lineLimit(2)
                        }
                        Spacer(minLength: 0)
                    }
                    .contentShape(Rectangle())
                }
                .help("Apri in anteprima")
                Button { request(.save) } label: {
                    Image(systemName: "arrow.down.to.line").foregroundStyle(Theme.accent)
                        .frame(width: 28, height: 30).contentShape(Rectangle())
                }
                .help("Salva con nome…")
                .accessibilityLabel("Salva allegato con nome")
            }
            .buttonStyle(.plain)
            .frame(width: 252)
            .disabled(loading || tooLarge)
        }
    }

    private enum Action { case thumbnail, preview, save }

    private func request(_ action: Action) {
        Task { await load(action) }
    }

    @MainActor private func load(_ action: Action) async {
        // A quick scroll back can start a fresh visibility task before the old
        // one finishes. Both can await the same download in MediaTransfer.
        guard !tooLarge, !loading || action == .thumbnail else { return }
        activeLoads += 1
        failure = nil
        defer { activeLoads -= 1 }
        do {
            let renderSticker = showSticker && action == .thumbnail
            let url = try await transfer.file(chat: chat, messageID: messageID, media: media, stickerPreview: renderSticker)
            guard !Task.isCancelled else { return }
            if renderSticker, visible {
                if let format = media.rasterStickerFormat(on: chat.provider) {
                    let result = try? await StickerDecoder.shared.readRaster(url, format: format)
                    guard !Task.isCancelled, visible else { return }
                    raster = result
                } else {
                    let vector = try? await StickerDecoder.shared.read(url, provider: chat.provider)
                    guard !Task.isCancelled, visible else { return }
                    animation = vector
                }
                unsupportedSticker = animation == nil && raster == nil
            } else if media.isImage, image == nil, raster == nil, visible {
                if media.kind != .sticker, media.mime == "image/gif", media.canAutoPreview {
                    let result = try? await StickerDecoder.shared.readRaster(url, format: .gif)
                    if !Task.isCancelled && visible { raster = result }
                }
                if raster == nil, !Task.isCancelled, visible {
                    let result = await Task.detached { MediaTransfer.thumbnail(at: url) }.value
                    if !Task.isCancelled && visible { image = result }
                }
            }
            switch action {
            case .thumbnail: break
            case .preview: preview(url)
            case .save: try await save(url)
            }
        } catch is CancellationError {
        } catch {
            if !Task.isCancelled { failure = error.localizedDescription }
        }
    }

    @MainActor private func save(_ source: URL) async throws {
        guard let window = NSApp.keyWindow else { return }
        let panel = NSSavePanel()
        panel.nameFieldStringValue = media.name
        guard await panel.beginSheetModal(for: window) == .OK, let destination = panel.url else { return }
        try await Task.detached {
            let content = try Data(contentsOf: source, options: .mappedIfSafe)
            try content.write(to: destination, options: .atomic)
        }.value
    }
}
