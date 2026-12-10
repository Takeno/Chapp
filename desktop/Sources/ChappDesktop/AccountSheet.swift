import CoreImage
import CoreImage.CIFilterBuiltins
import SwiftUI

struct AccountSheet: View {
    let provider: Provider
    let model: InboxModel

    @Environment(\.dismiss) private var dismiss
    @FocusState private var inputFocused: Bool
    @State private var input = ""

    private var account: Account? { model.account(provider) }
    private var challenge: String? { account?.challenge }
    private var isDiscord: Bool { provider == .discord && model.snapshot?.mode == .live }
    private var needsDiscordConsent: Bool { isDiscord && account?.state == "auth" && challenge == "connect" }
    private var isDiscordQRCode: Bool { isDiscord && account?.state == "auth" && challenge == "qr" }
    private var accountActionDisabled: Bool { model.submittingAccount || model.connectionError != nil }
    private var isEnteringLogin: Bool {
        guard provider == .telegram, model.snapshot?.mode == .live, account?.state == "auth" else {
            return false
        }
        return switch challenge {
        case "phone", "code", "email", "password": true
        default: false
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(spacing: 12) {
                ProviderMark(provider: provider, size: 37)
                VStack(alignment: .leading, spacing: 3) {
                    Text(provider.name)
                        .font(.system(size: 20, weight: .semibold))
                        .accessibilityAddTraits(.isHeader)
                    Text(statusTitle)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(Theme.secondary)
                }
                Spacer()
            }

            Rectangle().fill(Theme.frame).frame(height: 1)
            content

            if let error = model.accountError ?? model.connectionError {
                Label(error, systemImage: "exclamationmark.circle")
                    .font(.system(size: 12))
                    .foregroundStyle(Theme.warning)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack {
                Spacer()
                if isDiscordQRCode {
                    Button("Annulla") { model.authenticate("disconnect", provider: provider) }
                        .keyboardShortcut(.cancelAction)
                        .disabled(accountActionDisabled)
                    if model.connectionError != nil {
                        Button("Chiudi") { dismiss() }
                    }
                } else {
                    Button("Chiudi") { dismiss() }
                        .keyboardShortcut(.cancelAction)
                }
                if isEnteringLogin {
                    Button(actionLabel, action: submit)
                        .buttonStyle(.borderedProminent)
                        .keyboardShortcut(.defaultAction)
                        .disabled(!canSubmit)
                } else if needsDiscordConsent && model.connectionError == nil {
                    Button("Accetta e collega") { model.authenticate("connect", provider: provider) }
                        .buttonStyle(.borderedProminent)
                        .disabled(accountActionDisabled)
                } else if canDisconnectDiscord {
                    Button("Scollega Discord", role: .destructive) {
                        model.authenticate("disconnect", provider: provider)
                    }
                    .disabled(accountActionDisabled)
                } else if model.connectionError != nil {
                    Button("Riprova") { model.requestRefresh() }
                        .buttonStyle(.borderedProminent)
                }
            }
        }
        .padding(24)
        .frame(width: 414)
        .background(Theme.paper)
        .foregroundStyle(Theme.primary)
        .interactiveDismissDisabled(isDiscordQRCode && model.connectionError == nil)
        .onChange(of: challenge, initial: true) { _, _ in
            input = ""
            inputFocused = isEnteringLogin
        }
        .onChange(of: model.submittingAccount) { _, submitting in
            if !submitting { inputFocused = isEnteringLogin }
        }
        .onDisappear { input = "" }
    }

    private var statusTitle: String {
        if model.snapshot?.mode == .demo { return "Modalità demo" }
        if needsDiscordConsent { return "Da collegare" }
        if isDiscordQRCode { return "Conferma dal telefono" }
        if isDiscord && account?.state == "offline" { return "Temporaneamente offline" }
        if isDiscord && account?.state == "error" { return "Connessione interrotta" }
        return switch account?.state {
        case "ready": "Collegato"
        case "auth": "Accesso richiesto"
        case "connecting": "Connessione in corso"
        case "offline": "Scollegato"
        case "unconfigured": "Configurazione mancante nella build"
        case "error", "disabled": "Account da configurare"
        default: "Stato dell’account"
        }
    }

    @ViewBuilder
    private var content: some View {
        if model.snapshot?.mode == .demo {
            description("La demo usa conversazioni di esempio. Avvia la modalità Live per collegare il tuo account \(provider.name).")
        } else if isDiscord {
            discordContent
        } else if account?.state == "auth", challenge == "qr" {
            description("Sul telefono, apri WhatsApp e vai in Dispositivi collegati. Tocca Collega un dispositivo e inquadra questo codice.")
            qrCode
        } else if isEnteringLogin {
            loginForm
        } else if account?.state == "connecting" || (model.snapshot == nil && model.connectionError == nil) {
            HStack(spacing: 9) {
                ProgressView().controlSize(.small)
                description(accountDetail ?? "Chapp si sta collegando a \(provider.name).")
            }
        } else if account?.state == "ready" {
            description(accountDetail ?? "L’account è pronto. Le conversazioni disponibili appaiono nella posta in arrivo.")
        } else {
            description(accountDetail ?? "L’account \(provider.name) non è ancora disponibile.")
            if provider == .whatsapp, account?.state == "offline" {
                Button("Riconnetti WhatsApp") { model.authenticate("retry", provider: provider) }
                    .buttonStyle(.bordered)
                    .disabled(model.submittingAccount || model.connectionError != nil)
            }
        }
    }

    private var canDisconnectDiscord: Bool {
        guard isDiscord, model.connectionError == nil, let state = account?.state else { return false }
        return ["ready", "offline", "connecting", "error"].contains(state)
    }

    @ViewBuilder
    private var discordContent: some View {
        if needsDiscordConsent {
            Label("Chapp usa un’integrazione non ufficiale. Discord può sospendere il tuo account, anche in modo permanente.",
                  systemImage: "exclamationmark.triangle")
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(Theme.warning)
                .fixedSize(horizontal: false, vertical: true)
            description("Chapp si collega direttamente a Discord da questo Mac e salva la sessione nel Portachiavi. Vedrai solo le conversazioni individuali con gli amici.")
            if let detail = accountDetail { description(detail) }
        } else if isDiscordQRCode {
            description("Sul telefono, apri Discord, tocca il profilo e apri le Impostazioni. Scegli Scansiona codice QR, inquadra il codice qui sotto e conferma l’accesso sul telefono.")
            qrCode
        } else {
            switch account?.state {
            case "connecting":
                HStack(spacing: 9) {
                    ProgressView().controlSize(.small)
                    description(accountDetail ?? "Chapp si sta collegando a Discord.")
                }
            case "ready":
                description(accountDetail ?? "Le conversazioni individuali con gli amici appaiono nella posta in arrivo.")
                description("Lo stato di lettura e il silenziamento valgono solo in Chapp.")
            case "offline":
                if let detail = accountDetail { description(detail) }
                description("Chapp riproverà a collegarsi automaticamente.")
            default:
                description(accountDetail ?? "L’account Discord non è ancora disponibile.")
            }
            if canDisconnectDiscord {
                description("Scollegando Discord, rimuovi la sessione dal Portachiavi. Chapp conserva la cronologia locale e la nasconde dalla posta in arrivo.")
            }
        }
    }

    private var accountDetail: String? {
        guard let detail = account?.detail, !detail.isEmpty else { return nil }
        return detail
    }

    @ViewBuilder
    private var qrCode: some View {
        if let payload = accountDetail, let image = QRCode.image(for: payload) {
            Image(decorative: image, scale: 1)
                .interpolation(.none)
                .resizable()
                .scaledToFit()
                .frame(width: 190, height: 190)
                .padding(20)
                .background(.white, in: RoundedRectangle(cornerRadius: 7))
                .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(Theme.frame))
                .frame(maxWidth: .infinity)
                .accessibilityHidden(false)
                .accessibilityLabel("Codice QR per collegare \(provider.name)")
        } else {
            ProgressView().controlSize(.small)
                .frame(maxWidth: .infinity)
                .accessibilityLabel("Attesa del codice QR")
        }
    }

    private var loginForm: some View {
        VStack(alignment: .leading, spacing: 10) {
            if let detail = accountDetail { description(detail) }
            Text(inputLabel)
                .font(.system(size: 12, weight: .semibold))
                .accessibilityHidden(true)
            Group {
                if challenge == "password" {
                    SecureField(inputLabel, text: $input).textContentType(.password)
                } else {
                    TextField(inputLabel, text: $input, prompt: Text(prompt))
                        .textContentType(challenge == "code" ? .oneTimeCode : nil)
                }
            }
            .textFieldStyle(.roundedBorder)
            .focused($inputFocused)
            .disabled(model.submittingAccount)
            .onSubmit(submit)
            if model.submittingAccount {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    description("Verifica in corso…")
                }
            }
        }
    }

    private func description(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 13))
            .foregroundStyle(Theme.secondary)
            .fixedSize(horizontal: false, vertical: true)
    }

    private var inputLabel: String {
        switch challenge {
        case "phone": "Numero di telefono"
        case "email": "Indirizzo email"
        case "code": "Codice di verifica"
        case "password": "Password Telegram"
        default: "Dati di accesso"
        }
    }

    private var prompt: String {
        switch challenge {
        case "phone": "+39 000 000 0000"
        case "email": "nome@esempio.it"
        default: inputLabel
        }
    }

    private var actionLabel: String {
        challenge == "phone" || challenge == "email" ? "Continua" : "Verifica"
    }

    private var canSubmit: Bool {
        isEnteringLogin && !model.submittingAccount && model.connectionError == nil
            && !input.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private func submit() {
        guard canSubmit else { return }
        let value = challenge == "password" ? input : input.trimmingCharacters(in: .whitespacesAndNewlines)
        input = ""
        model.authenticate(value, provider: provider)
    }
}

private enum QRCode {
    private static let context = CIContext()

    static func image(for payload: String) -> CGImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(payload.utf8)
        filter.correctionLevel = "M"
        guard let image = filter.outputImage else { return nil }
        return context.createCGImage(image, from: image.extent)
    }
}
