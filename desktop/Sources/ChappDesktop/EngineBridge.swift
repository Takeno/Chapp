import Darwin
import Foundation

@MainActor
final class EngineBridge {
    enum Failure: LocalizedError {
        case missingHelper
        case stopped
        case timeout
        case rejected(String)

        var errorDescription: String? {
            switch self {
            case .missingHelper: "Impossibile trovare il motore locale di Chapp."
            case .stopped: "La connessione al motore locale si è interrotta."
            case .timeout: "Il motore locale non ha risposto in tempo."
            case let .rejected(message): message
            }
        }
    }

    private struct Request: Encodable {
        let id: String
        let method: String
        let provider: Provider?
        let chatID: String?
        let text: String?
        let throughID: String?
        let messageID: String?
        let replyToID: String?
        let active: Bool?
        var emoji: String?
        var removeReaction: Bool?
        var mutedUntil: Int64?
        var uploadID: String?
        var fileName: String?
    }

    private struct Route: Decodable {
        let id: String?
        let event: String?
    }

    private struct Reply<Result: Decodable>: Decodable {
        let result: Result?
        let error: String?
    }

    private struct Pending {
        let continuation: CheckedContinuation<Data, Error>
        let timeout: Task<Void, Never>
    }

    private struct Session {
        let id: UUID
        let process: Process
        let input: FileHandle
        let output: FileHandle
    }

    var onChange: (() -> Void)?
    var onIncoming: ((IncomingMessage) -> Void)?
    var onDisconnect: ((Error) -> Void)?

    private var session: Session?
    private var pending: [String: Pending] = [:]
    private var buffer = Data()
    private let helperOverride: URL?
    private let encoder = JSONEncoder()
    private let decoder = JSONDecoder()

    init(helperOverride: URL? = nil) {
        self.helperOverride = helperOverride
        // A helper can exit between composing a request and writing to its pipe.
        signal(SIGPIPE, SIG_IGN)
    }

    func request<Result: Decodable>(
        _ method: String,
        chat: ChatKey? = nil,
        provider: Provider? = nil,
        text: String? = nil,
        throughID: String? = nil,
        messageID: String? = nil,
        replyToID: String? = nil,
        emoji: String? = nil,
        removeReaction: Bool? = nil,
        uploadID: String? = nil,
        fileName: String? = nil,
        active: Bool? = nil,
        mutedUntil: Int64? = nil,
        as _: Result.Type
    ) async throws -> Result {
        if session == nil { try start() }
        guard let session else { throw Failure.stopped }
        let request = Request(id: UUID().uuidString, method: method, provider: chat?.provider ?? provider,
                              chatID: chat?.rawID, text: text, throughID: throughID, messageID: messageID,
                              replyToID: replyToID, active: active, emoji: emoji, removeReaction: removeReaction,
                              mutedUntil: mutedUntil,
                              uploadID: uploadID, fileName: fileName)
        let data = try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Data, Error>) in
            let timeout = Task { [weak self] in
                do { try await Task.sleep(for: .seconds(method == "media" || method == "sendMedia" ? 125 : 50)) } catch { return }
                self?.finish(id: request.id, with: .failure(Failure.timeout))
            }
            pending[request.id] = Pending(continuation: continuation, timeout: timeout)
            do {
                try write(request, to: session)
            } catch {
                disconnect(session.id)
            }
        }
        let reply = try decoder.decode(Reply<Result>.self, from: data)
        if let message = reply.error, !message.isEmpty { throw Failure.rejected(message) }
        if let result = reply.result { return result }
        // Go serializes empty slices as null.
        return try decoder.decode(Result.self, from: Data((Result.self == EmptyResult.self ? "{}" : "[]").utf8))
    }

    func setTyping(_ active: Bool, chat: ChatKey) {
        sendActivity("typing", active: active, chat: chat)
    }

    func setForeground(_ active: Bool) {
        sendActivity("foreground", active: active)
    }

    private func sendActivity(_ method: String, active: Bool, chat: ChatKey? = nil) {
        guard let session else { return }
        let request = Request(id: UUID().uuidString, method: method, provider: chat?.provider,
                              chatID: chat?.rawID, text: nil, throughID: nil, messageID: nil,
                              replyToID: nil, active: active)
        // These updates are transient. Write them in UI event order and discard their replies.
        do { try write(request, to: session) } catch { disconnect(session.id) }
    }

    private func write(_ request: Request, to session: Session) throws {
        var line = try encoder.encode(request)
        line.append(10)
        try session.input.write(contentsOf: line)
    }

    // The stop command uses a separate control connection. It cannot start a
    // disconnected daemon, and quitting never waits for an in-flight media fetch.
    func stopEngine() {
        onDisconnect = nil
        onChange = nil
        onIncoming = nil
        let control = Process()
        control.executableURL = helperURL
        control.arguments = ["stop"]
        control.standardInput = FileHandle.nullDevice
        control.standardOutput = FileHandle.nullDevice
        control.standardError = FileHandle.nullDevice
        try? control.run()
    }

    private var helperURL: URL {
        if let helperOverride {
            return helperOverride
        } else if let override = ProcessInfo.processInfo.environment["CHAPP_BIN"], !override.isEmpty {
            return URL(fileURLWithPath: override)
        } else {
            let executable = Bundle.main.executableURL ?? URL(fileURLWithPath: CommandLine.arguments[0])
            return executable.deletingLastPathComponent().appendingPathComponent("chapp")
        }
    }

    private func start() throws {
        let helper = helperURL
        guard FileManager.default.isExecutableFile(atPath: helper.path) else { throw Failure.missingHelper }

        let process = Process()
        let input = Pipe()
        let output = Pipe()
        let id = UUID()
        process.executableURL = helper
        process.arguments = ["ipc"]
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        let reader = output.fileHandleForReading
        reader.readabilityHandler = { [weak self] handle in
            let bytes = handle.availableData
            if bytes.isEmpty { handle.readabilityHandler = nil }
            DispatchQueue.main.async { [weak self] in
                self?.consume(bytes, from: id)
            }
        }

        do {
            try process.run()
        } catch {
            reader.readabilityHandler = nil
            throw error
        }
        session = Session(id: id, process: process, input: input.fileHandleForWriting, output: reader)
    }

    private func consume(_ bytes: Data, from id: UUID) {
        guard session?.id == id else { return }
        guard !bytes.isEmpty else {
            disconnect(id)
            return
        }
        buffer.append(bytes)
        while let delimiter = buffer.firstIndex(of: 10) {
            let line = Data(buffer[..<delimiter])
            buffer.removeSubrange(...delimiter)
            guard let route = try? decoder.decode(Route.self, from: line) else { continue }
            if let id = route.id {
                finish(id: id, with: .success(line))
            } else if route.event == "changed" {
                onChange?()
            } else if route.event == "incoming", let message = try? decoder.decode(IncomingMessage.self, from: line) {
                onIncoming?(message)
            }
        }
    }

    private func finish(id: String, with result: Result<Data, Error>) {
        guard let request = pending.removeValue(forKey: id) else { return }
        request.timeout.cancel()
        request.continuation.resume(with: result)
    }

    private func disconnect(_ id: UUID) {
        guard let session, session.id == id else { return }
        self.session = nil
        session.output.readabilityHandler = nil
        try? session.output.close()
        try? session.input.close()
        if session.process.isRunning { session.process.terminate() }
        buffer.removeAll()
        let outstanding = pending
        pending.removeAll()
        for request in outstanding.values {
            request.timeout.cancel()
            request.continuation.resume(throwing: Failure.stopped)
        }
        onDisconnect?(Failure.stopped)
    }
}
