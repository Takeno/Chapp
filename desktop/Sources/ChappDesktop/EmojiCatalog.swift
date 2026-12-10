import Foundation

struct EmojiQuery: Equatable {
    let prefix: String
    let range: NSRange

    static func find(in text: String, selection: NSRange) -> Self? {
        guard selection.length == 0, let caret = Range(selection, in: text)?.lowerBound else { return nil }
        var start = caret
        while start > text.startIndex {
            let previous = text.index(before: start)
            if !isAliasCharacter(text[previous]) { break }
            start = previous
        }
        guard start > text.startIndex, start < caret, text[start].isLetter else { return nil }
        let colon = text.index(before: start)
        guard text[colon] == ":" else { return nil }
        if colon > text.startIndex {
            let beforeColon = text[text.index(before: colon)]
            guard !isAliasCharacter(beforeColon), beforeColon != ":" else { return nil }
        }

        // Include the word after the caret so accepting from the middle replaces the whole alias.
        var end = caret
        while end < text.endIndex, isAliasCharacter(text[end]) { end = text.index(after: end) }
        if end < text.endIndex, text[end] == ":" { end = text.index(after: end) }
        return Self(prefix: String(text[start..<caret]), range: NSRange(colon..<end, in: text))
    }

    private static func isAliasCharacter(_ character: Character) -> Bool {
        character.isLetter || character.isNumber || character == "_" || character == "-"
    }
}

struct EmojiSuggestion: Identifiable, Equatable {
    let glyph: String
    let title: String
    fileprivate let primary: String
    fileprivate let terms: [String]

    var id: String { glyph }

    fileprivate init(_ glyph: String, _ title: String, _ aliases: String) {
        self.glyph = glyph
        self.title = title
        primary = EmojiCatalog.normalize(String(aliases.prefix { !$0.isWhitespace }))
        terms = [EmojiCatalog.normalize(title)] +
            (title + " " + aliases).split(separator: " ").map { EmojiCatalog.normalize(String($0)) }
    }
}

enum EmojiCatalog {
    static let quickReactions = ["👍", "❤️", "😂", "😮", "😢", "🙏"].compactMap { byGlyph[$0] }

    static func title(for glyph: String) -> String {
        byGlyph[glyph]?.title ?? glyph
    }

    static func reactionChoices(for query: String) -> [EmojiSuggestion] {
        let value = query.trimmingCharacters(in: .whitespacesAndNewlines)
        if value.isEmpty {
            let quick = Set(quickReactions.map(\.glyph))
            return catalog.filter { !quick.contains($0.glyph) }
        }
        if let match = byGlyph[value] { return [match] }
        return suggestions(for: value, limit: catalog.count)
    }

    private static let byGlyph = Dictionary(uniqueKeysWithValues: catalog.map { ($0.glyph, $0) })

    static func suggestions(for prefix: String, limit: Int = 6) -> [EmojiSuggestion] {
        let term = normalize(prefix)
        guard !term.isEmpty, limit > 0 else { return [] }
        var named: [EmojiSuggestion] = []
        var exact: [EmojiSuggestion] = []
        var prefixes: [EmojiSuggestion] = []
        var contained: [EmojiSuggestion] = []
        for entry in catalog {
            if entry.primary == term || entry.terms.first == term {
                named.append(entry)
            } else if entry.terms.contains(term) {
                exact.append(entry)
            } else if entry.terms.contains(where: { $0.hasPrefix(term) }) {
                prefixes.append(entry)
            } else if term.count > 2, entry.terms.contains(where: { $0.contains(term) }) {
                contained.append(entry)
            }
        }
        return Array((named + exact + prefixes + contained).prefix(limit))
    }

    fileprivate static func normalize(_ token: String) -> String {
        token.folding(options: [.diacriticInsensitive, .caseInsensitive], locale: Locale(identifier: "en_US_POSIX"))
            .filter { $0 != "_" && $0 != "-" && !$0.isWhitespace }
    }

    private static let catalog: [EmojiSuggestion] = [
        .init("😀", "Sorriso", "grin happy smile sorridente felice"),
        .init("😃", "Sorriso grande", "smiley happy joy contento"),
        .init("😄", "Sorriso allegro", "smile happy grinning laughter"),
        .init("😁", "Sorriso raggiante", "beam grin teeth beaming denti"),
        .init("😆", "Risata", "laugh laughing rire ridere xd"),
        .init("😅", "Risata nervosa", "sweat_smile sweat nervous sollievo"),
        .init("😂", "Lacrime di gioia", "joy lol tears laugh ridere piangere"),
        .init("🤣", "Rotola dalle risate", "rofl laughing rido rotolando"),
        .init("🙂", "Sorriso leggero", "slightly_smiling smile mild"),
        .init("🙃", "Sottosopra", "upside_down sarcasmo ironic capovolto"),
        .init("😉", "Occhiolino", "wink eye ammicca"),
        .init("😊", "Guance rosse", "blush smile cute shy timido"),
        .init("😇", "Aureola", "angel halo innocent angelo"),
        .init("🥰", "Sorriso con cuori", "love loved hearts amore"),
        .init("😍", "Occhi a cuore", "heart_eyes crush ammirazione innamorato"),
        .init("🤩", "Occhi a stella", "star_struck star eyes entusiasta"),
        .init("😘", "Bacio", "kiss blowing_kiss love"),
        .init("😗", "Fischio", "kissing whistle"),
        .init("😋", "Goloso", "yum yummy delicious leccarsi"),
        .init("😜", "Lingua e occhiolino", "wink tongue silly scherzo"),
        .init("🤪", "Faccia matta", "zany crazy fool pazzo"),
        .init("🤔", "Pensieroso", "thinking hmm think pensare dubbio"),
        .init("🤨", "Sopracciglio alzato", "eyebrow skeptical dubbioso"),
        .init("😐", "Neutro", "neutral meh indifferent"),
        .init("😑", "Impassibile", "expressionless straight_face"),
        .init("🙄", "Occhi al cielo", "eye_roll annoyed insofferente"),
        .init("😏", "Sorrisetto", "smirk malizia furbo"),
        .init("😌", "Sollevato", "relieved peace calm relax"),
        .init("😔", "Pensieroso triste", "pensive sad thoughtful"),
        .init("😴", "Sonno", "sleep sleepy sleeping zzz dormire"),
        .init("😷", "Mascherina", "mask sick illness malato"),
        .init("🤒", "Febbre", "fever thermometer sick termometro"),
        .init("🤮", "Vomito", "vomit puke sick nausea"),
        .init("🥵", "Caldo", "hot sweating heat"),
        .init("🥶", "Freddo", "cold freezing freeze ghiacciato"),
        .init("🤯", "Testa che esplode", "mind_blown explode wow"),
        .init("🥳", "Festa", "party party_face celebration festeggia"),
        .init("😎", "Occhiali da sole", "sunglasses cool figo"),
        .init("🤓", "Nerd", "nerdy glasses studioso"),
        .init("😮", "Sorpresa", "wow surprised gasp stupore"),
        .init("😳", "Imbarazzo", "flushed shame shy arrossire"),
        .init("🥺", "Supplica", "pleading please prego occhioni"),
        .init("🥹", "Commosso", "holding_tears emotional tears"),
        .init("😢", "Lacrima", "cry sad tear pianto"),
        .init("😭", "Pianto forte", "sob loudly_crying tristezza"),
        .init("😱", "Urlo", "scream horror shock paura"),
        .init("😤", "Sbuffo", "triumph huff steam frustrato"),
        .init("😠", "Arrabbiato", "angry annoyed rabbia"),
        .init("😡", "Furioso", "rage mad pouting collera"),
        .init("🤬", "Imprecazione", "cursing swear profanity parolaccia"),
        .init("🫠", "Sciogliersi", "melting embarrassed liquefatto"),
        .init("🤫", "Silenzio", "shush quiet segreto"),
        .init("🤭", "Mano sulla bocca", "giggle oops risatina"),
        .init("🤐", "Bocca cucita", "zipper quiet segreto"),
        .init("🫡", "Saluto militare", "salute respect"),
        .init("🤗", "Abbraccio", "hug hugging abraço"),
        .init("💀", "Teschio", "skull dead death morte"),
        .init("👻", "Fantasma", "ghost halloween"),
        .init("👽", "Alieno", "alien ufo extraterrestre"),
        .init("🤖", "Robot", "bot robotics"),
        .init("😺", "Gatto sorridente", "cat kitty happy micio"),
        .init("😹", "Gatto che ride", "cat joy laughing"),
        .init("🙈", "Non vedo", "see_no_evil monkey scimmia"),
        .init("🙉", "Non sento", "hear_no_evil monkey"),
        .init("🙊", "Non parlo", "speak_no_evil monkey"),
        .init("👍", "Pollice su", "thumbs_up thumbsup like mi_piace approvazione"),
        .init("👎", "Pollice giù", "thumbs_down thumbsdown dislike"),
        .init("👏", "Applauso", "clap applaud bravo"),
        .init("🙌", "Mani alzate", "raised_hands hooray urrà"),
        .init("👋", "Ciao", "wave hello hi goodbye saluto"),
        .init("🤝", "Stretta di mano", "handshake deal accordo"),
        .init("🙏", "Grazie", "pray thanks folded_hands per_favore preghiera"),
        .init("👌", "Perfetto", "ok_hand ok okay bene"),
        .init("✌️", "Vittoria", "peace victory due"),
        .init("🤞", "Dita incrociate", "crossed_fingers luck fortuna"),
        .init("💪", "Forza", "muscle strong flex bicipite palestra"),
        .init("👊", "Pugno", "fist bump punch"),
        .init("✊", "Pugno alzato", "raised_fist"),
        .init("👈", "Indica a sinistra", "point_left left"),
        .init("👉", "Indica a destra", "point_right right"),
        .init("👀", "Occhi", "eyes look guarda"),
        .init("🫶", "Cuore con le mani", "heart_hands love"),
        .init("❤️", "Cuore", "heart red_heart cuore_rosso rosso love amore"),
        .init("🧡", "Cuore arancione", "orange_heart"),
        .init("💛", "Cuore giallo", "yellow_heart"),
        .init("💚", "Cuore verde", "green_heart"),
        .init("💙", "Cuore blu", "blue_heart"),
        .init("💜", "Cuore viola", "purple_heart"),
        .init("🖤", "Cuore nero", "black_heart"),
        .init("🤍", "Cuore bianco", "white_heart"),
        .init("💔", "Cuore spezzato", "broken_heart heartbreak"),
        .init("💕", "Due cuori", "two_hearts"),
        .init("💖", "Cuore scintillante", "sparkling_heart"),
        .init("🔥", "Fuoco", "fire flame fiamma"),
        .init("✨", "Scintille", "sparkles shine luci magia"),
        .init("⭐", "Stella", "star favorite preferito"),
        .init("🌟", "Stella luminosa", "glowing_star"),
        .init("💯", "Cento", "hundred points percent cento_per_cento"),
        .init("💥", "Esplosione", "boom collision bang"),
        .init("🎉", "Coriandoli", "tada party celebrate festa auguri"),
        .init("🎊", "Palla di coriandoli", "confetti celebration festa"),
        .init("🎂", "Torta di compleanno", "birthday cake auguri"),
        .init("🎁", "Regalo", "gift present sorpresa"),
        .init("🎈", "Palloncino", "balloon birthday"),
        .init("🏆", "Trofeo", "trophy winner coppa premio"),
        .init("🏅", "Medaglia", "medal sport premio"),
        .init("✅", "Spunta verde", "check done success fatto completato"),
        .init("❌", "Croce rossa", "cross x no error errore"),
        .init("⚠️", "Attenzione", "warning caution avviso"),
        .init("❗", "Esclamazione", "exclamation important"),
        .init("❓", "Domanda", "question help"),
        .init("💡", "Idea", "bulb lightbulb lampadina"),
        .init("📌", "Puntina", "pin bookmark segnala"),
        .init("🔔", "Campanella", "bell ring notification avviso"),
        .init("🕒", "Orologio", "clock time orario"),
        .init("📅", "Calendario", "calendar data date"),
        .init("📎", "Graffetta", "paperclip attach allegato"),
        .init("📷", "Fotocamera", "camera photo foto"),
        .init("🎵", "Nota musicale", "music note musica"),
        .init("🎧", "Cuffie", "headphones audio musica"),
        .init("🎮", "Videogioco", "game controller gaming"),
        .init("💻", "Computer", "computer laptop codice"),
        .init("☕", "Caffè", "coffee espresso hot_beverage"),
        .init("🍵", "Tè", "tea matcha tisana"),
        .init("🍕", "Pizza", "pizza food"),
        .init("🍝", "Pasta", "spaghetti noodle food"),
        .init("🍔", "Hamburger", "hamburger burger food"),
        .init("🍟", "Patatine", "fries french_fries food"),
        .init("🍣", "Sushi", "sushi food"),
        .init("🍦", "Gelato", "icecream ice_cream"),
        .init("🍫", "Cioccolato", "chocolate sweet"),
        .init("🍓", "Fragola", "strawberry fruit"),
        .init("🍋", "Limone", "lemon fruit"),
        .init("🍺", "Birra", "beer drink"),
        .init("🥂", "Brindisi", "cheers champagne toast"),
        .init("🍷", "Vino", "wine drink"),
        .init("🍹", "Cocktail", "tropical_drink drink"),
        .init("🐶", "Cane", "dog puppy cucciolo"),
        .init("🐱", "Gatto", "cat pet micio"),
        .init("🐭", "Topo", "mouse"),
        .init("🐰", "Coniglio", "rabbit bunny"),
        .init("🦊", "Volpe", "fox"),
        .init("🐻", "Orso", "bear"),
        .init("🐼", "Panda", "panda"),
        .init("🦋", "Farfalla", "butterfly"),
        .init("🐝", "Ape", "bee honey"),
        .init("🌹", "Rosa", "rose flower"),
        .init("🌻", "Girasole", "sunflower flower"),
        .init("🌷", "Tulipano", "tulip flower"),
        .init("🍀", "Quadrifoglio", "four_leaf_clover luck fortuna"),
        .init("🌱", "Germoglio", "seedling plant pianta"),
        .init("🌍", "Terra", "earth globe world mondo"),
        .init("☀️", "Sole", "sun sunny bel_tempo"),
        .init("🌙", "Luna", "moon night notte"),
        .init("☁️", "Nuvola", "cloud cloudy"),
        .init("🌧️", "Pioggia", "rain rainy weather"),
        .init("❄️", "Neve", "snow snowflake winter"),
        .init("⚡", "Fulmine", "lightning bolt thunder"),
        .init("🌈", "Arcobaleno", "rainbow pride"),
        .init("🏖️", "Spiaggia", "beach sea mare vacanza"),
        .init("⛰️", "Montagna", "mountain hike salita"),
        .init("🏠", "Casa", "house home"),
        .init("🚗", "Auto", "car macchina"),
        .init("🚲", "Bicicletta", "bike bicycle bici"),
        .init("🚆", "Treno", "train travel"),
        .init("✈️", "Aereo", "airplane plane flight volo"),
        .init("🚀", "Razzo", "rocket launch"),
        .init("⚽", "Calcio", "soccer football goal palla"),
        .init("🏀", "Pallacanestro", "basketball basket"),
        .init("🎾", "Tennis", "tennis sport"),
        .init("🧘", "Yoga", "meditation zen meditazione"),
        .init("🇮🇹", "Italia", "italy flag bandiera italiano"),
        .init("🇬🇧", "Regno Unito", "uk flag united_kingdom inglese"),
        .init("🇺🇸", "Stati Uniti", "usa flag united_states america"),
    ]
}
