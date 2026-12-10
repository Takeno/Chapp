# Chapp

Client macOS per riunire le conversazioni WhatsApp, Telegram e Discord in un’inbox nativa. La modalità predefinita è **Live**, con un account personale per servizio. Il profilo demo usa dati separati.

## Avvio rapido

Servono macOS 14 o successivo, Go 1.26, Python 3 e gli strumenti da riga di comando Apple con Swift 6. Per la prima build occorre accesso al proxy dei moduli Go e a GitHub. SwiftPM scarica [Lottie](https://github.com/airbnb/lottie-spm), incluso nel bundle da `make build`.

```sh
make live
```

Per le aperture successive basta fare doppio clic su `build/Chapp.app`. Dopo l’aggiornamento esci con **⌘Q** e riapri il bundle. Al primo collegamento il client rileva il demone della versione precedente e lo riavvia sullo stesso profilo.

Per le prove usa `make demo` oppure `CHAPP_MODE=demo ./build/Chapp.app/Contents/MacOS/ChappDesktop`. Il profilo demo contiene otto conversazioni locali e simula la digitazione prima della risposta automatica. I target di test selezionano esplicitamente questa modalità.

## Collegare gli account

Apri **Account** e scegli il servizio.

- **WhatsApp** — Sul telefono scegli **Dispositivi collegati → Collega un dispositivo** e inquadra il QR mostrato da Chapp. Il connettore usa la libreria non ufficiale [whatsmeow](https://github.com/tulir/whatsmeow).
- **Telegram** — Con l’app configurata, accedi con numero di telefono, codice di verifica ed eventuale password 2FA. Chapp riutilizza la sessione Telegram ai successivi avvii.
- **Discord** — Scegli **Accetta e collega**, poi inquadra il QR con l’app Discord sul telefono e conferma l’accesso. Scansiona solo il codice mostrato sul tuo Mac. Non servono chiavi da inserire in `.env.local`.

### Discord sul Mac

**Il collegamento è facoltativo e non ufficiale. Discord può limitare, sospendere o chiudere l’account anche per l’uso del token personale in un altro client.** Il filtro amici non elimina questo rischio. Consulta la [guida di sicurezza di Discord](https://discord.com/safety/360044104071-tips-against-spam-and-hacking) e la [ricerca sul rischio di sospensione](tasks/discord-ban-risk.md).

Il motore sul Mac comunica con Discord via HTTPS e WebSocket, senza passare da Beeper, Matrix o altri servizi di sincronizzazione. Il QR usa una chiave temporanea e il motore controlla che l’impronta ricevuta corrisponda alla chiave prima di mostrarlo. La sessione è salvata nel Portachiavi locale per profilo. Se Discord richiede un CAPTCHA o altre verifiche, Chapp interrompe l’accesso. Controlla l’app ufficiale prima di riprovare.

- Chapp mostra solo DM individuali già aperti con amici confermati. Per iniziare una nuova conversazione, aprila prima in Discord. Il Gateway dell’account può consegnare anche dati di server, gruppi e altri contatti. Chapp li filtra sul Mac e non importa quei messaggi nella cache.
- Al collegamento Chapp richiede fino a 30 messaggi per ciascuna delle 10 chat più recenti. Per le altre chat richiede la stessa quantità alla prima apertura. I messaggi importati non generano notifiche. I messaggi successivi arrivano in tempo reale.
- Puoi scrivere, rispondere e modificare testi fino a 2.000 unità UTF-16. Chapp ricontrolla l’amicizia su Discord prima degli invii, delle modifiche e delle operazioni sulle reazioni. Se la verifica fallisce, l’operazione si ferma. Le chat vengono nascoste quando l’amicizia è revocata o la connessione viene meno.
- Letture, silenziamento e chat fissate restano locali. Chapp mostra quando l’amico scrive, senza trasmettere la tua digitazione.
- Puoi aggiungere e rimuovere più reazioni Unicode sullo stesso messaggio. Le emoji personalizzate dei server e le super reazioni sono escluse.
- Chapp mostra gli avatar degli amici e supporta foto, video, audio, documenti e GIF. In un messaggio con più allegati mostra il primo valido. Il limite locale è 32 MiB e Discord può applicare un limite di invio inferiore. Chapp recupera gli allegati dal CDN o dal proxy Discord senza inviare il token dell’account a questi host.
- Gli sticker Discord compatibili in formato PNG, APNG, GIF e Lottie sono visibili nella conversazione. Dal menu contestuale scegli **Invia di nuovo lo sticker** e conferma per riutilizzarlo nella stessa chat, se Discord lo consente. La bozza rimane intatta.
- Al primo avvio dopo l’aggiornamento, gli allegati e le reazioni dei messaggi già presenti vengono recuperati entro la finestra dello storico recente. I messaggi più vecchi possono continuare a comparire come non supportati.
- **Account → Discord → Scollega Discord** interrompe il collegamento e rimuove la sessione dal Portachiavi. La cronologia resta nella cache SQLite locale, in chiaro, nascosta dall’inbox. Per revocare anche la sessione sul servizio, usa la gestione dei dispositivi in Discord.

### Configurare Telegram alla compilazione

Ottieni le credenziali dell’applicazione su [my.telegram.org/apps](https://my.telegram.org/apps). Inseriscile in `.env.local` nella radice del progetto, già escluso da Git.

```dotenv
TELEGRAM_API_ID=
TELEGRAM_API_HASH=
```

Esci da Chapp con **⌘Q** ed esegui `make live` per ricompilare e avviare l’app, oppure `make build` per creare soltanto il bundle. Dopo ogni modifica delle chiavi ricompila e riapri Chapp. Il client aggiorna automaticamente il demone residente alla prima connessione con la nuova configurazione.

Puoi anche esportare entrambe le variabili prima della build. La coppia nell’ambiente di compilazione ha precedenza sul file. L’ID deve essere un intero positivo a 32 bit e l’hash deve contenere 32 cifre esadecimali. Con entrambi i valori vuoti rimangono disponibili WhatsApp, Discord e la demo. Una configurazione parziale o malformata interrompe la build.

Il binario `chappd` contiene le credenziali Telegram, estraibili da chiunque disponga del bundle. Il file `.env.local` rimane nella cartella del progetto. Le credenziali precedentemente salvate nel Portachiavi rimangono lì e la nuova versione usa quelle incorporate.

Se un demone rimane attivo dopo la chiusura forzata dell’app, usa `make stop-live` o `make stop-demo`.

## Comandi della finestra

- Se stai rispondendo a un messaggio, il primo **Esc** rimuove la citazione e il secondo chiude la chat. Senza una risposta attiva, **Esc** chiude subito la chat. La bozza resta salvata.
- **⌘W** chiude la finestra. Chapp rimane attiva e continua a ricevere i messaggi.
- Fai clic sull’icona nel Dock o usa **⌘0** in Chapp per riaprire la finestra.
- **⌘Q** termina Chapp e richiede l’arresto del motore del profilo corrente.

Per correggere un messaggio di testo inviato fai clic destro e scegli **Modifica**. Con il campo di scrittura vuoto e attivo, **↑** richiama il tuo ultimo messaggio. **Invio** conferma la modifica, la **×** la annulla. La bozza della chat rimane disponibile. I servizi possono rifiutare modifiche in base al tempo trascorso e ai permessi della chat.

Per rispondere fai doppio clic su una bolla o scegli **Rispondi** dal menu contestuale. L’anteprima sopra il campo di scrittura identifica il messaggio citato. La **×** rimuove la citazione e conserva la bozza.

Trascina il puntatore sul testo di un messaggio o di una didascalia e premi **⌘C** per copiare la parte selezionata. Nel menu contestuale trovi **Copia selezione** e **Copia** per l’intero testo. Un clic su un link web lo apre nel browser predefinito. Puoi anche scegliere **Copia link**. Chapp usa HTTPS per i domini senza protocollo esplicito.

Fai clic sulla citazione dentro una risposta per centrare il messaggio originale ed evidenziarlo per 2,5 secondi. Se è fuori dagli ultimi 200 messaggi, Chapp carica una porzione della cronologia locale. **Vai ai più recenti** riporta in fondo alla chat. Se il messaggio manca dalla cache, Chapp lo segnala e conserva la posizione corrente.

### Reazioni

Passa il puntatore su un messaggio e fai clic sulla faccina accanto alla bolla, oppure scegli **Aggiungi reazione** dal menu contestuale. Scegli una delle sei emoji rapide o usa **+** per cercare nel catalogo in italiano o inglese. Puoi anche fare clic su una reazione già presente sotto il messaggio per aggiungere la tua al conteggio.

Una spunta indica le tue reazioni. Fai clic di nuovo sulla stessa emoji per rimuoverla. Scegliere un’altra emoji aggiunge una reazione su Discord e sostituisce la precedente su WhatsApp e Telegram. Se il servizio rifiuta la scelta, Chapp mostra l’errore e mantiene la reazione precedente.

### Messaggi non supportati

Chapp mostra **Unsupported message** e l’ID originale nella conversazione. Passa il puntatore sulla bolla per vedere il tipo nativo oppure scegli **Copia ID messaggio** dal menu contestuale. La cache locale `inbox.sqlite3` conserva il tipo nativo e, se disponibile entro 1 MiB per messaggio, il contenuto serializzato. Su WhatsApp usa il protobuf `waE2E.Message` con il contesto tecnico rimosso. Su Telegram usa l’oggetto media TL con l’identificatore del costruttore. Se il servizio consegna una versione supportata dello stesso messaggio, Chapp aggiorna la bolla e rimuove il payload diagnostico. Sono esclusi gli eventi di servizio, le modifiche a contenuto non supportato e i contenuti soggetti a restrizioni di condivisione, autodistruzione o visualizzazione singola.

Per trovare il tipo e la dimensione del payload, apri il database con `sqlite3 -readonly` ed esegui questa query sostituendo `<id>` con l’ID copiato. Lo stesso ID può comparire in più chat o servizi, quindi verifica `provider` e `chat` nel risultato.

```sql
SELECT provider, chat, id, unsupported_kind, length(unsupported_payload) AS payload_bytes
FROM messages
WHERE id = '<id>' AND unsupported_kind <> '';
```

## Emoji e allegati

La faccina accanto al campo di scrittura apre il selettore emoji di macOS. Per cercare dalla tastiera scrivi `:` seguito da una lettera, ad esempio `:cuore` o `:coffee`. I suggerimenti usano un catalogo locale di nomi italiani e inglesi. Scegli con **↑** e **↓**, poi premi **Tab** o **Invio** per inserire l’emoji nella bozza. **Esc** chiude i suggerimenti.

Usa la graffetta, premi **⌘U** o trascina un file nella chat. Puoi inviare una foto, un video, un audio o un documento per messaggio, fino a **32 MiB**. Aggiungi una didascalia facoltativa di massimo 1024 caratteri e premi **Invio**. Puoi anche rispondere a un messaggio con un allegato. Su WhatsApp le GIF e gli audio con didascalia vengono inviati come documenti.

Per incollare uno screenshot, copia un’area dello schermo con **⌃⇧⌘4** e premi **⌘V** nel campo di scrittura. Puoi anche incollare una singola immagine copiata dal Finder. La miniatura compare nella bozza, il testo già scritto diventa la didascalia e la risposta selezionata resta attiva. Premi **Invio** per spedire o **×** per togliere l’immagine. L’incolla del testo rimane quello di macOS.

Quando entrano nell’area visibile, Chapp scarica automaticamente le immagini fino a 8 MiB, gli sticker Telegram fino a 64 KiB, quelli WhatsApp fino a 2 MiB e quelli Discord compatibili. Le GIF allegate entro 8 MiB si animano nella conversazione se compatibili. Le GIF incorporate come video si aprono in Anteprima rapida nei formati supportati da macOS. Per gli altri allegati il download parte su richiesta. Fai clic sull’allegato per aprire **Anteprima rapida** o sulla freccia di download per salvarne una copia. I formati visualizzabili e riproducibili dipendono da macOS. Il limite di 32 MiB vale anche per i download. Sono esclusi i media a visualizzazione singola e quelli con timer di autodistruzione.

### Sticker WhatsApp

Chapp mostra gli sticker WebP statici e animati e le animazioni vettoriali WhatsApp compatibili (`.was`) direttamente nella conversazione. Riconosce anche gli sticker inviati dai dispositivi collegati e quelli inclusi nella cronologia sincronizzata. Gli sticker che le versioni precedenti avevano scartato compaiono se WhatsApp li trasmette di nuovo. Le immagini WebP condivise come foto mantengono la visualizzazione normale.

La riproduzione si ferma quando lo sticker esce dall’area visibile o la finestra perde il focus. Con **Riduci movimento** di macOS viene mostrato un fotogramma statico. La freccia salva l’originale. Gli sticker incompatibili restano disponibili come allegati, se il servizio ne consente ancora il download. Il supporto WhatsApp riguarda la visualizzazione e le citazioni. Allegare un WebP continua a inviarlo come file multimediale ordinario.

### Sticker animati Telegram

Chapp riproduce i file `.tgs` direttamente nella conversazione e nella bozza. L’animazione si ferma quando la finestra perde il focus. Con **Riduci movimento** di macOS vedi un fotogramma statico. La freccia sullo sticker salva il file originale.

Per inviare uno sticker usa la graffetta o trascina il file `.tgs` nella chat Telegram e premi **Invio** senza didascalia. Il motore verifica i [requisiti del formato Telegram](https://core.telegram.org/stickers#animated-stickers) per dimensioni, durata e peso. Con una didascalia, su WhatsApp o in caso di rifiuto esplicito del formato sticker da parte di Telegram, Chapp invia il file come documento. Se l’animazione è danneggiata o incompatibile, il file resta accessibile come allegato.

## Notifiche e conferme di lettura

Al primo avvio live di Chapp.app, consenti le notifiche di macOS. Puoi modificare la scelta e la visibilità delle anteprime in **Impostazioni di Sistema → Notifiche → Chapp**. Quando la finestra è visibile e attiva, Chapp silenzia banner e suono della conversazione aperta. In secondo piano, con la finestra ridotta a icona o dopo **⌘W**, anche la conversazione selezionata può generare avvisi se le sue notifiche sono attive. Fai clic sull’avviso per riaprire la conversazione. Cronologia importata, modifiche, duplicati e messaggi propri restano silenziosi. La demo verifica gli eventi locali senza chiedere il permesso o mostrare banner.

Fai clic destro su una chat WhatsApp o Telegram. Nel sottomenu **Silenzia** scegli **1 ora**, **8 ore**, **1 settimana** o **Sempre**. La campanella barrata accanto al titolo indica che la chat è silenziata. Scegli **Riattiva notifiche** dal menu della chat per ripristinare banner e suono. Chapp sincronizza il silenziamento con il servizio. Il badge sul Dock include tutti i messaggi da leggere delle chat visibili, comprese le chat silenziate. Si aggiorna anche a finestra chiusa e scompare quando il totale torna a zero.

**Inviato** compare sotto l’ultimo messaggio accettato dal servizio. Nelle chat private WhatsApp e Telegram, **Letto alle HH:mm** compare sotto l’ultimo messaggio con lettura confermata dal destinatario. Se è anche l’ultimo invio, compare soltanto la conferma di lettura. Se il servizio conferma la lettura ma l’ora è sconosciuta, compare **Letto**. Chapp usa l’ora locale del Mac. Le letture parziali nei gruppi sono escluse.

## Conversazioni e foto profilo

Fai clic destro su una chat e scegli **Fissa in alto** o **Rimuovi dalle fissate**. Chapp conserva le chat fissate nel profilo locale e le mostra in cima alla barra laterale anche con i filtri **Tutte**, **Da leggere** o di un singolo servizio.

Selezionando una conversazione, il cursore passa al campo del messaggio. WhatsApp e Telegram mostrano chi scrive sia nell’elenco sia sopra il campo di scrittura. Il badge **Demo** compare solo nel profilo di prova. La UI segnala l’attività mentre modifichi una bozza e la interrompe all’invio, al cambio di chat, alla perdita del focus o dopo quattro secondi di pausa. Il contenuto della bozza resta nella UI. L’engine fa scadere gli indicatori ricevuti dopo sette secondi senza aggiornamenti. WhatsApp richiede la presenza online per recapitare gli eventi di digitazione. Chapp la attiva mentre l’app è in primo piano.

Le foto profilo di WhatsApp e Telegram compaiono nell’elenco, nell’intestazione della chat e accanto ai messaggi ricevuti. Chapp carica le miniature su richiesta. Quando il servizio non fornisce una foto, rimangono visibili le iniziali. La cache SQLite del profilo conserva le miniature con una validità di 24 ore e riprova dopo un’ora per le foto assenti o private. La UI ridimensiona le immagini e limita la cache in memoria a 4 MiB.

Quando apri una conversazione in primo piano e l’ultimo messaggio diventa visibile, Chapp accoda le letture fino a quel punto. Su Telegram aggiorna la cronologia della chat, inclusi gruppi e canali. Su WhatsApp sincronizza lo stato con il telefono e invia le ricevute secondo le impostazioni di privacy. La coda SQLite sopravvive alla chiusura e riprova alla riconnessione. Per le chat già lette solo localmente, alla prima apertura Chapp sincronizza l’ultimo messaggio ricevuto fino al punto visualizzato.

## Architettura

```text
ChappDesktop (SwiftUI) ── JSON su stdio ── chapp ── socket Unix ── chappd
                                                                    │
                                                        engine/core + SQLite
                                                                    │
                                                  core.Provider
                                                       ┌────────────┼────────────┐
                                                   whatsmeow     gotd/td     Discord
```

| Percorso | Responsabilità |
| --- | --- |
| `desktop/Sources/ChappDesktop/` | Viste e stato dell’inbox, DTO del contratto e trasporto asincrono. |
| `engine/core/` | Contratti dei provider, identità dell’account, cronologia, reazioni, presenza temporanea e coda persistente delle letture. |
| `engine/providers/whatsapp/` e `engine/providers/telegram/` | Login, sessioni, sincronizzazione recente, conversione di eventi e ID nativi. |
| `engine/providers/discord/` | Accesso QR, Portachiavi, Gateway, filtro amici, DM, reazioni, avatar e allegati. |
| `engine/core/demo/` | Dati di esempio e risposta locale attraverso il contratto dei provider. |
| `engine/host/` | Composizione dei connettori, ciclo di vita, socket e client IPC leggero. |

Il processo residente mantiene le connessioni anche a finestra chiusa. I cambiamenti generano una notifica sul socket. La UI aggiorna elenco e conversazione a partire dalla cache comune. Il piano e i criteri di verifica sono in [tasks/plan.md](tasks/plan.md).

### Contratto dei connettori

Ogni servizio registrato nell’engine deve implementare [`core.Provider`](engine/core/types.go). Il compilatore controlla il contratto anche per la demo.

| Metodo | Comportamento richiesto |
| --- | --- |
| `Run` | Pubblica l’identità dell’account live prima dei dati, lo stato `ready` a ogni connessione, messaggi e avvio/fine della digitazione tramite `Event.Typing`. Usa gli stessi ID di chat e mittente per messaggi e digitazione. |
| `Auth` | Gestisce la risposta alla richiesta di accesso attiva. |
| `Send` | Invia il testo con l’eventuale riferimento nativo al messaggio citato e restituisce l’ID assegnato dal servizio. |
| `Edit` | Modifica il testo di un messaggio proprio sul servizio. Restituisce successo dopo la conferma del servizio. |
| `SetReaction` | Imposta la reazione dell’account al messaggio originale o la rimuove con una stringa vuota. Attende la conferma del servizio e restituisce l’eventuale aggiornamento nativo. |
| `SetTyping` | Comunica inizio, rinnovo e fine della digitazione. Gli eventi offline scadono senza essere riprodotti alla riconnessione. |
| `MarkRead` | Sincronizza le letture ricevute nella stessa chat. Restituisce successo dopo la conferma del servizio. Deve tollerare la ripetizione dello stesso gruppo di letture. |
| `SetMute` | Implementa `MuteProvider`. Aggiorna il silenziamento della chat e restituisce successo dopo la conferma del servizio. |

Un connettore che riceve conferme per i messaggi in uscita pubblica `Event.Read` con la chat, gli ID dei messaggi letti e `ReadAt` in secondi Unix. Il valore `-1` indica una lettura confermata senza data. Il core conserva la prima ora di lettura nota e aggiorna la revisione della chat senza alterare il numero di messaggi da leggere.

I connettori pubblicano `Event.Mute` con l’ID della chat e `Until` durante la sincronizzazione e quando il servizio segnala nuovi valori. Il valore `0` riattiva le notifiche, `-1` indica un silenziamento senza scadenza e un valore positivo indica la scadenza in secondi Unix.

Il core gestisce scadenza della digitazione, coda persistente e nuovi tentativi delle letture. La demo e Discord confermano letture e silenziamento in locale. Discord usa `ChatAccess` per controllare anche i dati in cache e `HistoryRequester` per importare le chat su richiesta. Le foto profilo (`AvatarProvider`) e la presenza globale (`AvailabilityProvider`) rimangono estensioni facoltative.

I connettori che gestiscono allegati implementano `MediaProvider` con `SendMedia` e `DownloadMedia`. La UI riceve i metadati in `Message.Media` e la didascalia in `Message.Text`. Il motore conserva separatamente i riferimenti privati necessari al download. Solo i metadati pubblici attraversano il canale JSON.

Per un nuovo connettore aggiungi l’asserzione `var _ core.Provider = (*Provider)(nil)` e test del protocollo per gli eventi di digitazione in entrambe le direzioni, la conferma di lettura e gli errori del servizio. Il [test di una rete simulata](engine/core/provider_test.go) verifica il percorso comune. La UI riceve gli aggiornamenti tramite lo stesso contratto IPC per tutti i servizi.

### Reazioni nel core

Di norma `react` gestisce una reazione emoji standard per account e messaggio. Ripetere la stessa scelta la mantiene, cambiarla sostituisce la precedente e `"emoji":""` la rimuove. Omettere `emoji` è un errore. Per Discord il client invia la singola emoji e il campo booleano `removeReaction`. Il valore `true` la rimuove e `false` la aggiunge, preservando le altre reazioni. Il motore risolve il messaggio originale nella conversazione indicata e salva la modifica dopo la conferma. Un rifiuto del servizio lascia intatto lo stato locale.

Ogni elemento di `Message.Reactions` riporta `emoji`, `count` e `mine`. Gli identificativi dei partecipanti rimangono privati nel motore. Il core riconosce una singola sequenza [Unicode Emoji 18.0](https://www.unicode.org/Public/18.0.0/emoji/emoji-test.txt) e unifica varianti come ❤ e ❤️. Per aggiornare i dati usa [lo script di generazione](scripts/reaction_emoji.py). La build include la [licenza Unicode](engine/core/internal/emoji/LICENSE.txt).

I connettori pubblicano `Event.Reactions` insieme al messaggio o come evento autonomo. WhatsApp specifica il partecipante e l’orario in millisecondi, anche per le rimozioni. Telegram fornisce i conteggi completi tramite `Summary` e può segnalare con `KeepMine` che la scelta personale è sconosciuta. Una lista vuota azzera i conteggi. `AsOf` indica quando è iniziato il recupero di una pagina, così una risposta lenta non annulla un evento più recente. Su Telegram il motore conserva le emoji personalizzate già selezionate quando aggiorna quelle standard. Le reazioni personalizzate e a pagamento non compaiono nei conteggi di Chapp.

Una variazione effettiva incrementa la revisione della conversazione. Ordine, anteprima, stato di lettura e notifiche di nuovi messaggi restano invariati. Il motore conserva fino a 512 eventi anticipati per un massimo di 24 ore in attesa dei rispettivi messaggi.

### Contratto IPC

`chapp ipc` avvia il demone del profilo su richiesta. Ogni riga è un oggetto JSON UTF-8. Le risposte riportano l’ID della richiesta. Un evento spontaneo `{"event":"changed"}` richiede di rileggere i dati e può essere accorpato ad altri eventi. L’evento `incoming` contiene `provider`, `chatID`, `messageID`, `title`, `sender` e `text`. Il motore lo emette ai client connessi dopo il salvataggio di ogni nuovo messaggio ricevuto in una chat con notifiche attive.

| Metodo | Input aggiuntivi | Risultato |
| --- | --- | --- |
| `snapshot` | — | Modalità, stati degli account e conversazioni ordinate per attività. Ogni chat può includere `pinned: true` e `mutedUntil` per un silenziamento attivo. |
| `setPinned` | `provider`, `chatID`, `active` | Fissa la chat nel profilo locale con `true` o la rimuove dalle fissate con `false`. |
| `setMute` | `provider`, `chatID`, `mutedUntil` | Aggiorna le notifiche sul servizio. Usa `0` per riattivarle, `-1` per silenziare senza scadenza o una data futura in secondi Unix. |
| `messages` | `provider`, `chatID`, `messageID` facoltativo | Ultimi 200 messaggi locali oppure il messaggio indicato e fino a 100 messaggi per lato, in ordine cronologico. Include `avatarID`, `edited`, `replyTo`, `reactions` e `unsupported.kind` quando presenti e gli indicatori `lastSent` e `lastReadAt` calcolati sull’intera chat. Il payload nativo rimane nella cache locale. |
| `avatar` | `provider`, `chatID` della chat o del mittente | Miniatura in `image` codificata in Base64 oppure `{}` se assente. La risposta è asincrona e usa l’ID della richiesta. |
| `send` | `provider`, `chatID`, `text`, `replyToID` facoltativo | Conferma dopo l’invio al provider e il salvataggio locale. |
| `prepareMedia` | `provider`, `chatID` | Crea un file temporaneo privato e restituisce `path` e `uploadID`. Il client copia il contenuto nel file. |
| `sendMedia` | `provider`, `chatID`, `uploadID`, `fileName`, `text` e `replyToID` facoltativi | Consuma il file una sola volta e invia l’allegato con l’eventuale didascalia e citazione. |
| `sendSticker` | `provider`, `chatID`, `messageID` | Reinvia lo sticker Discord di un messaggio salvato nella stessa chat. |
| `media` | `provider`, `chatID`, `messageID` | Recupera l’allegato dalla cache o dal servizio e restituisce il percorso locale in `path`. Per gli sticker WAS compatibili restituisce anche `stickerPath` con il JSON per l’anteprima. |
| `recoverSticker` | `provider`, `chatID`, `messageID` | Chiede al telefono una copia di uno sticker ricevuto in una chat diretta WhatsApp, già identificato dalla sessione ma assente dalla cronologia locale. Importa lo sticker senza notifiche o nuovi non letti. Il file si scarica con `media`. |
| `edit` | `provider`, `chatID`, `messageID`, `text` | Modifica un messaggio proprio, conservando ID, posizione e orario. |
| `react` | `provider`, `chatID`, `messageID`, `emoji`, `removeReaction` facoltativo per Discord | Imposta, sostituisce o rimuove la reazione. Rileggi `messages` dopo la conferma. |
| `refreshReactions` | `provider`, `chatID`, `messageIDs` | Su Telegram aggiorna da 1 a 100 ID distinti già nella chat, al massimo una volta ogni 15 secondi per chat. Il client può richiederlo per i messaggi visibili. Su servizi privi di `ReactionRefresher` restituisce `{}` senza accedere alla rete. |
| `read` | `provider`, `chatID`, `throughID` | Richiede l’ID dell’ultimo messaggio visibile e accoda la sincronizzazione con il servizio selezionato. |
| `typing` | `provider`, `chatID`, `active` | Segnala l’inizio o la fine della digitazione. |
| `foreground` | `active` | Aggiorna la presenza del client corrente. |
| `auth` | `provider`, `text` | Inoltra la risposta alla richiesta di accesso corrente. |
| `info` | — | PID e modalità del demone, utili per misurare la memoria. |

Una risposta di errore contiene `error` al posto di `result`. Un'interruzione durante `send`, `sendMedia` o `sendSticker` può lasciare l’esito incerto. Controlla la cronologia prima di ripetere l’invio.

## Dati e limiti del POC

Il percorso predefinito è `~/Library/Application Support/Chapp/{demo,live}/`. Contiene cache, socket e sessioni con permessi riservati all’utente macOS. Il testo dei messaggi, le foto profilo, gli allegati nella cache `media/` e i file di sessione sono salvati su disco senza cifratura applicativa. Per usare altri account, assegna a `CHAPP_DATA_DIR` una directory separata prima dell’avvio. Il core associa ogni rete del profilo alla prima identità autenticata.

WhatsApp importa fino a 30 giorni di cronologia resa disponibile dal telefono. Telegram prova a caricare fino a 40 chat principali e 20 archiviate, con 30 messaggi per chat e un limite di 45 secondi per la sincronizzazione iniziale. Chiamate, cancellazioni sincronizzate e avvio automatico al login sono fuori da questa versione. WhatsApp può cambiare il protocollo dei dispositivi collegati.

## Verifiche

```sh
make test
make smoke
```

I test Discord di `make test` usano dati sintetici e server simulati. Due verifiche facoltative controllano separatamente il collegamento anonimo a Discord fino alla ricezione del QR, senza mostrarlo, e il Portachiavi con una voce di prova rimossa al termine.

```sh
go -C engine/providers/discord test -tags discord_probe -run TestAnonymousQRNegotiation -count=1
go -C engine/providers/discord test -tags discord_keychain_probe -run TestIsolatedKeychainRoundTrip -count=1
```

Lo smoke test richiede Python 3 e usa una directory temporanea. Verifica invio di testo e allegati, aggiunta, sostituzione e rimozione delle reazioni, recupero dalla cache, indicatore di digitazione, risposta asincrona, lettura, distacco del client e ripristino dopo un riavvio completo del demone. Riporta l’RSS del solo engine demo.

Per il collaudo live collega entrambi gli account e usa una chat di prova per ciascuna rete. Invia e ricevi un testo, chiudi la finestra con **⌘W**, fatti inviare un messaggio da un altro account e verifica che il clic sulla notifica riapra la chat giusta. Controlla anche l’aggiornamento di **Inviato** quando il destinatario legge un tuo messaggio. Ripeti dopo **⌘Q** e il riavvio dell’app per controllare il recupero delle sessioni. Per confrontare la memoria con l’obiettivo indicativo di 100 MB, misura i tre processi a sincronizzazione terminata, poi ripeti con la finestra chiusa. La somma degli RSS comprende pagine condivise e non equivale alla memoria fisica esclusiva.

```sh
ps -axo pid,rss,comm | grep -E '/(ChappDesktop|chappd|chapp)$'
```

### Misure sul Mac di sviluppo

Prima della modifica del comportamento di **⌘W**, il 10 dicembre 2026, dopo un invio e una risposta in modalità demo, `footprint --noCategories` ha riportato **62 MB complessivi** con la finestra aperta. In quella versione alla chiusura dell’ultima finestra sono terminati SwiftUI e il client IPC. Il demone rimasto attivo misurava **circa 7 MB di footprint**. Gli RSS rilevati nelle due condizioni erano rispettivamente circa 138 MiB sommati e 18,4 MiB per il solo demone.

Sono misure della build release arm64 con otto chat dimostrative. Il confronto con l’obiettivo di 100 MB con entrambi gli account collegati richiede una misura live dopo la sincronizzazione. Nel collaudo di rete è stato verificato l’arrivo di un QR WhatsApp dal servizio di pairing. La prova di invio, ricezione e ripristino delle sessioni personali richiede il collegamento degli account.
