# Piano del POC Chapp

Il primo traguardo è leggere e scambiare messaggi di testo WhatsApp e Telegram da un’unica finestra macOS. Il secondo è osservare il consumo del processo residente separatamente dal costo dell’interfaccia. Il riferimento iniziale è la roadmap [Interfaccia locale WhatsApp Telegram](chatgpt-conversation://6b19e7a7-1c08-83eb-93ce-9d8628037fef).

| Passo | Implementazione | Criterio di verifica |
| --- | --- | --- |
| 1 | Contratto Go comune e cache SQLite | Lo stesso ID su reti diverse rimane distinto. Un evento ripetuto compare una sola volta. |
| 2 | Una conversazione demo dal provider fino alla UI | Invio locale, ordinamento, conteggio dei messaggi da leggere e persistenza al riavvio. |
| 3 | Due connettori indipendenti in parallelo | Compilazione contro le librerie reali, normalizzazione degli eventi e gestione degli stati di accesso. |
| 4 | Inbox nativa ispirata a Beeper | Filtri per rete, selezione, cronologia, composizione e accesso agli account dalla finestra. |
| 5 | Verifica integrata | Avvio su profilo isolato, round trip IPC, ripristino dello storico e rilevazione della RAM indicando modalità e processi. |

## Confini

La UI SwiftUI consuma un contratto JSON locale. Un piccolo comando inoltra le righe JSON al socket Unix privato del profilo. Il demone Go possiede sessioni e cache, e continua a ricevere eventi a finestra chiusa. Gli adattatori conoscono whatsmeow e gotd/td. Il core conosce solo messaggi, conversazioni, stati di accesso e l’interfaccia dei provider. I dati demo hanno un profilo dedicato.

## Collaudo con account personali

Il percorso live richiede la scansione del QR WhatsApp e l’accesso Telegram con numero e codice su una build dotata di credenziali applicative. Stabilità delle sessioni e obiettivo indicativo di 100 MB totali in idle vanno misurati sul Mac dopo la sincronizzazione di entrambi gli account. Il POC include emoji e un allegato per messaggio fino a 32 MiB. La sincronizzazione completa dello storico resta fuori ambito.
