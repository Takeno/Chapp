import SwiftUI

struct PeerAvatar: View {
    let peer: ChatKey
    let name: String
    let size: CGFloat
    let model: InboxModel

    @State private var loaded: Loaded?

    private struct Loaded {
        let peer: ChatKey
        let image: CGImage
    }

    private struct Request: Equatable {
        let peer: ChatKey
        let ready: Bool
    }

    var body: some View {
        let ready = model.connectionError == nil && model.account(peer.provider)?.state == "ready"
        let request = Request(peer: peer, ready: ready)
        Group {
            if let loaded, loaded.peer == peer {
                Image(decorative: loaded.image, scale: 2)
                    .resizable()
                    .scaledToFill()
                    .frame(width: size, height: size)
                    .clipShape(Circle())
                    .accessibilityHidden(true)
            } else {
                Avatar(name: name, size: size)
            }
        }
        .task(id: request) { await load(request) }
    }

    private func load(_ request: Request) async {
        guard !Task.isCancelled else { return }
        let peer = request.peer
        if let cached = model.avatars.cachedImage(for: peer) {
            loaded = Loaded(peer: peer, image: cached)
            return
        }
        guard request.ready else { return }

        do {
            try await loadImage(for: peer)
        } catch {
            // A missing photo is a successful empty reply. Retry only after an IPC error.
            do {
                try await Task.sleep(for: .seconds(1))
                try await loadImage(for: peer)
            } catch {}
        }
    }

    private func loadImage(for peer: ChatKey) async throws {
        if let image = try await model.avatars.image(for: peer), !Task.isCancelled {
            loaded = Loaded(peer: peer, image: image)
        }
    }
}
