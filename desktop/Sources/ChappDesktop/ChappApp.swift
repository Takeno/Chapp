import AppKit
import SwiftUI

@main
struct ChappApp: App {
    @NSApplicationDelegateAdaptor(ChappApplicationDelegate.self) private var appDelegate
    @State private var model = InboxModel()
    @Environment(\.openWindow) private var openWindow

    var body: some Scene {
        Window("Chapp", id: "inbox") {
            InboxView(model: model)
                .frame(minWidth: 860, minHeight: 540)
                .tint(Theme.accent)
                .background {
                    InboxWindowReference(onAttach: appDelegate.attachWindow)
                        .allowsHitTesting(false)
                        .accessibilityHidden(true)
                }
                .task {
                    appDelegate.attach(model) { [openWindow] in openWindow(id: "inbox") }
                    model.start()
                }
        }
        .defaultSize(width: 1120, height: 720)
        .windowStyle(.hiddenTitleBar)
        .windowResizability(.contentMinSize)
        .commands {
            CommandGroup(after: .windowArrangement) {
                Button("Mostra Chapp") { openWindow(id: "inbox") }
                    .keyboardShortcut("0")
            }
            CommandGroup(after: .sidebar) {
                Button("Aggiorna messaggi") { model.requestRefresh() }
                    .keyboardShortcut("r")
                Divider()
                ForEach(model.availableProviders) { provider in
                    Button("Account \(provider.name)…") { model.manage(provider) }
                }
            }
        }
    }
}

@MainActor
final class ChappApplicationDelegate: NSObject, NSApplicationDelegate {
    private weak var model: InboxModel?
    private weak var inboxWindow: NSWindow?
    private var reopen: (() -> Void)?
    private let notifications = DesktopNotifications()
    private var pendingChat: ChatKey?

    func applicationWillFinishLaunching(_ notification: Notification) {
        notifications.start(shouldSuppress: { [weak self] chat in
            self?.foregroundConversation.suppressesNotice(for: chat) == true
        }) { [weak self] chat in
            guard let self else { return }
            if let model { model.openNotification(chat) }
            else { pendingChat = chat }
            reopen?()
            NSApp.activate()
        }
    }

    func attach(_ model: InboxModel, reopen: @escaping () -> Void) {
        self.model = model
        self.reopen = reopen
        model.onIncoming = { [weak self] in self?.notifications.post($0) }
        model.onUnreadCountChange = { [weak self] count in self?.updateDockBadge(count) }
        updateDockBadge(model.snapshot?.unreadCount ?? 0)
        if let pendingChat {
            self.pendingChat = nil
            model.openNotification(pendingChat)
        }
    }

    func attachWindow(_ window: NSWindow) {
        inboxWindow = window
    }

    private var foregroundConversation: ForegroundConversation {
        let visible = inboxWindow.map { window in
            window.isVisible && !window.isMiniaturized && window.occlusionState.contains(.visible)
        } ?? false
        return ForegroundConversation(chat: model?.selection, appIsActive: NSApp.isActive,
                                      windowIsVisible: visible, windowIsKey: inboxWindow?.isKeyWindow == true)
    }

    static func dockBadgeLabel(for count: Int) -> String? {
        count > 0 ? String(count) : nil
    }

    private func updateDockBadge(_ count: Int) {
        NSApp.dockTile.badgeLabel = Self.dockBadgeLabel(for: count)
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows visible: Bool) -> Bool {
        guard !visible, let reopen else { return true }
        reopen()
        return false
    }

    func applicationWillTerminate(_ notification: Notification) {
        model?.quit()
    }
}

private struct InboxWindowReference: NSViewRepresentable {
    let onAttach: (NSWindow) -> Void

    func makeNSView(context: Context) -> WindowView {
        let view = WindowView()
        view.onAttach = onAttach
        return view
    }

    func updateNSView(_ view: WindowView, context: Context) {}

    final class WindowView: NSView {
        var onAttach: ((NSWindow) -> Void)?

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            if let window { onAttach?(window) }
        }
    }
}
