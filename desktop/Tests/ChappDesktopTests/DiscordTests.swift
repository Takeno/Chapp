@testable import ChappDesktop
import Foundation
import Testing

struct DiscordTests {
    @Test @MainActor
    func discordAccountCanRequestAndCancelItsQRCode() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("chapp")
        try Self.fixture.write(to: helper, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)

        let model = InboxModel(bridge: EngineBridge(helperOverride: helper))
        defer { model.quit() }
        model.start()
        try await waitUntil { model.account(.discord)?.challenge == "connect" }
        #expect(model.availableProviders.contains(.discord))

        model.manage(.discord)
        #expect(model.accountSheet == .discord)
        model.authenticate("connect", provider: .discord)
        try await waitUntil { model.account(.discord)?.challenge == "qr" && !model.submittingAccount }
        #expect(model.account(.discord)?.detail == "https://discord.com/ra/test")

        model.authenticate("disconnect", provider: .discord)
        try await waitUntil { model.account(.discord)?.challenge == "connect" && !model.submittingAccount }
        #expect(model.accountError == nil)
    }

    @MainActor
    private func waitUntil(
        sourceLocation: SourceLocation = #_sourceLocation, _ condition: () -> Bool
    ) async throws {
        let timeout = ContinuousClock.now.advanced(by: .seconds(3))
        while !condition(), ContinuousClock.now < timeout {
            try await Task.sleep(for: .milliseconds(10))
        }
        try #require(condition(), sourceLocation: sourceLocation)
    }

    private static let fixture = #"""
    #!/bin/sh
    [ "$1" = ipc ] || exit 1
    challenge=connect
    while IFS= read -r line; do
      id=$(printf '%s\n' "$line" | sed -E 's/.*"id":"([^"]+)".*/\1/')
      case "$line" in
      *'"method":"snapshot"'*)
        detail=null
        [ "$challenge" != qr ] || detail='"https://discord.com/ra/test"'
        printf '{"id":"%s","result":{"mode":"live","accounts":[{"provider":"discord","state":"auth","challenge":"%s","detail":%s}],"chats":[]}}\n' "$id" "$challenge" "$detail"
        ;;
      *'"method":"auth"'*)
        case "$line" in *'"provider":"discord"'*) ;; *) exit 2 ;; esac
        case "$line" in
        *'"text":"connect"'*) [ "$challenge" = connect ] || exit 2; challenge=qr ;;
        *'"text":"disconnect"'*) [ "$challenge" = qr ] || exit 2; challenge=connect ;;
        *) exit 2 ;;
        esac
        printf '{"id":"%s","result":{}}\n' "$id"
        ;;
      *'"method":"foreground"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
      *) exit 2 ;;
      esac
    done
    """#
}
