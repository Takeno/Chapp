package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"

	_ "github.com/mattn/go-sqlite3"
)

type Store struct {
	db  *sql.DB
	dir string
}

func OpenStore(dir string) (*Store, error) {
	file := url.URL{Scheme: "file", Path: filepath.Join(dir, "inbox.sqlite3")}
	db, err := sql.Open("sqlite3", file.String()+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
	CREATE TABLE IF NOT EXISTS chats (
	    provider TEXT, id TEXT, title TEXT NOT NULL, PRIMARY KEY(provider,id)
	);
	CREATE TABLE IF NOT EXISTS messages (
	    provider TEXT, chat TEXT, id TEXT, sender TEXT NOT NULL, body TEXT NOT NULL,
	    ts INTEGER NOT NULL, outgoing INTEGER NOT NULL, unread INTEGER NOT NULL,
	    PRIMARY KEY(provider,chat,id), FOREIGN KEY(provider,chat) REFERENCES chats(provider,id)
	);
	CREATE INDEX IF NOT EXISTS timeline ON messages(provider,chat,ts DESC);
	CREATE INDEX IF NOT EXISTS unread_messages ON messages(provider,chat) WHERE unread=1;
	CREATE TABLE IF NOT EXISTS accounts (provider TEXT PRIMARY KEY, native_id TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS metadata (key TEXT PRIMARY KEY);
	CREATE TABLE IF NOT EXISTS avatars (
	    provider TEXT, peer TEXT, image BLOB, expires INTEGER NOT NULL, PRIMARY KEY(provider,peer)
	);
	DELETE FROM avatars WHERE expires <= unixepoch();
	`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateMessages(db); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS avatar_senders ON messages(provider,sender_id) WHERE outgoing=0"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(mediaSchema + reactionSchema + chatSettingsSchema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, dir: dir}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func apply(tx *sql.Tx, event Event) error {
	if event.EditOnly {
		m := event.Message
		if m == nil || m.ID == "" || m.ChatID == "" {
			return errors.New("Modifica senza messaggio valido")
		}
		if m.Unsupported != nil {
			return nil
		}
		if m.Text == "" && m.Media == nil {
			return errors.New("Modifica senza messaggio valido")
		}
		res, err := tx.Exec(`UPDATE messages SET body=?,edited=1,unsupported_kind='',unsupported_payload=NULL
            WHERE provider=? AND chat=? AND id=? AND outgoing=?
              AND (outgoing=1 OR sender_id='' OR sender_id=?)`,
			m.Text, event.Provider, m.ChatID, m.ID, m.Outgoing, m.SenderID)
		if err == nil && m.Media != nil {
			n, err := res.RowsAffected()
			if err != nil || n == 0 {
				return err
			}
			return storeMedia(tx, event.Provider, *m, true)
		}
		return err
	}
	if c := event.Chat; c != nil && c.ID != "" && c.Title != "" {
		_, err := tx.Exec(`INSERT INTO chats(provider,id,title) VALUES(?,?,?) ON CONFLICT(provider,id)
			DO UPDATE SET title=excluded.title`, event.Provider, c.ID, c.Title)
		if err != nil {
			return err
		}
	}
	if m := event.Message; m != nil && m.ID != "" && m.ChatID != "" {
		if _, err := tx.Exec("INSERT OR IGNORE INTO chats(provider,id,title) VALUES(?,?,?)", event.Provider, m.ChatID, m.ChatID); err != nil {
			return err
		}
		var quote Quote
		if m.ReplyTo != nil && m.ReplyTo.ID != "" {
			quote = *m.ReplyTo
		}
		var kind string
		var payload []byte
		conflict := upsertSupportedMessage
		if m.Unsupported != nil {
			kind, payload = m.Unsupported.Kind, m.Unsupported.Payload
			if kind == "" {
				kind = "unknown"
			}
			if len(payload) == 0 || len(payload) > maxUnsupportedPayloadBytes {
				payload = nil
			}
			conflict = fillUnsupportedPayload
		}
		_, err := tx.Exec(`INSERT INTO messages(provider,chat,id,sender,body,ts,outgoing,unread,sender_id,native_chat,native_order,
			edited,reply_id,reply_sender,reply_body,unsupported_kind,unsupported_payload)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(provider,chat,id) DO UPDATE SET `+conflict,
			event.Provider, m.ChatID, m.ID, m.Sender, m.Text, m.Time, m.Outgoing,
			!m.Outgoing && !event.History, m.SenderID, m.NativeChatID, m.Sequence, m.Edited, quote.ID, quote.Sender, quote.Text, kind, payload)
		if err == nil && m.Media != nil && m.Unsupported == nil {
			return storeMedia(tx, event.Provider, *m, m.Edited)
		}
		return err
	}
	return nil
}

// An unsupported redelivery can fill in missing raw bytes for the same kind.
// The original message's content and read state remain intact.
const fillUnsupportedPayload = `
	unsupported_payload=excluded.unsupported_payload
	WHERE messages.outgoing=excluded.outgoing AND messages.unsupported_kind=excluded.unsupported_kind
		AND messages.unsupported_payload IS NULL AND excluded.unsupported_payload IS NOT NULL`

const maxUnsupportedPayloadBytes = 1 << 20

// A supported delivery can replace a placeholder in place, keeping its position
// and any read, reaction, or reply state associated with the existing row.
const upsertSupportedMessage = `
	sender_id=COALESCE(NULLIF(messages.sender_id,''),excluded.sender_id),
	native_chat=COALESCE(NULLIF(messages.native_chat,''),excluded.native_chat),
	body=CASE WHEN messages.unsupported_kind<>'' OR (excluded.edited AND NOT messages.edited) THEN excluded.body ELSE messages.body END,
	edited=CASE WHEN messages.unsupported_kind<>'' THEN excluded.edited ELSE MAX(messages.edited,excluded.edited) END,
	reply_id=COALESCE(NULLIF(messages.reply_id,''),excluded.reply_id),
	reply_sender=COALESCE(NULLIF(messages.reply_sender,''),excluded.reply_sender),
	reply_body=COALESCE(NULLIF(messages.reply_body,''),excluded.reply_body),
	unsupported_kind='', unsupported_payload=NULL
	WHERE messages.outgoing=excluded.outgoing AND (
		messages.unsupported_kind<>''
		OR (messages.sender_id='' AND excluded.sender_id<>'')
		OR (excluded.edited AND NOT messages.edited)
		OR (excluded.reply_id<>'' AND (messages.reply_id='' OR (messages.reply_id=excluded.reply_id AND messages.reply_body='' AND excluded.reply_body<>''))))`

func (s *Store) Apply(event Event) error {
	_, _, err := s.applyEvent(event, false)
	return err
}

func (s *Store) applyEvent(event Event, trackIncoming bool) (*IncomingMessage, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var incoming *IncomingMessage
	if m := event.Message; trackIncoming && !event.History && !event.EditOnly && m != nil && !m.Outgoing && m.ID != "" && m.ChatID != "" {
		// A duplicate UPSERT can also update metadata. Check existence in the
		// same transaction to distinguish those updates from the first insert.
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM messages WHERE provider=? AND chat=? AND id=?)",
			event.Provider, m.ChatID, m.ID).Scan(&exists); err != nil {
			return nil, false, err
		}
		if !exists {
			incoming = &IncomingMessage{Provider: event.Provider, ChatID: m.ChatID, MessageID: m.ID, Sender: m.Sender, Text: m.preview(event.Provider)}
		}
	}
	if err = apply(tx, event); err != nil {
		return nil, false, err
	}
	muteChanged, err := applyMute(tx, event)
	if err != nil {
		return nil, false, err
	}
	reactionsChanged, err := applyReactions(tx, event)
	if err != nil {
		return nil, false, err
	}
	if event.Read != nil {
		if err := applyOutgoingRead(tx, event.Provider, *event.Read); err != nil {
			return nil, false, err
		}
	}
	if incoming != nil {
		var muted bool
		if err := tx.QueryRow(`SELECT c.title, s.chat IS NOT NULL FROM chats c `+joinActiveMute+
			" WHERE c.provider=? AND c.id=?", incoming.Provider, incoming.ChatID).Scan(&incoming.Title, &muted); err != nil {
			return nil, false, err
		}
		if muted {
			incoming = nil
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return incoming, reactionsChanged || muteChanged, nil
}

// SeedOnce writes the demo profile atomically. A restart preserves read markers and replies.
func (s *Store) SeedOnce(events []Event) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT OR IGNORE INTO metadata VALUES('demo-v1')")
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err != nil || added == 0 {
		return err
	}
	for _, e := range events {
		if err := apply(tx, e); err != nil {
			return err
		}
		if _, err := applyMute(tx, e); err != nil {
			return err
		}
		if _, err := applyReactions(tx, e); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Chats() ([]ChatRow, error) {
	rows, err := s.db.Query(`SELECT c.provider,c.id,c.title,COALESCE(NULLIF(m.body,''),` + unsupportedPreviewSQL("m") + `,a.label,''),COALESCE(m.ts,0), c.revision,
		EXISTS(SELECT 1 FROM messages p WHERE p.provider=c.provider AND p.chat=c.id AND p.receipt_state=1),
		COALESCE((SELECT r.unread=0 AND r.receipt_state=0 FROM messages r
		    WHERE r.provider=c.provider AND r.chat=c.id AND r.outgoing=0
		    ORDER BY r.ts DESC,r.native_order DESC,r.rowid DESC LIMIT 1),0),
		(SELECT count(*) FROM messages r WHERE r.provider=c.provider AND r.chat=c.id AND r.unread=1),
		COALESCE(s.muted_until,0), p.chat IS NOT NULL
		FROM chats c LEFT JOIN messages m ON m.rowid=(SELECT x.rowid FROM messages x
		WHERE x.provider=c.provider AND x.chat=c.id ORDER BY x.ts DESC,x.native_order DESC,x.rowid DESC LIMIT 1)
		LEFT JOIN attachments a ON a.provider=m.provider AND a.chat=m.chat AND a.id=m.id
		LEFT JOIN chat_pins p ON p.provider=c.provider AND p.chat=c.id
		` + joinActiveMute + `
        ORDER BY COALESCE(m.ts,0) DESC, c.title,c.provider,c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chats := []ChatRow{}
	for rows.Next() {
		var c ChatRow
		if err := rows.Scan(&c.Provider, &c.ID, &c.Title, &c.Preview, &c.Time, &c.MessageRevision, &c.ReadPending, &c.NeedsReadSync, &c.Unread, &c.MutedUntil, &c.Pinned); err != nil {
			return nil, err
		}
		chats = append(chats, c)
	}
	return chats, rows.Err()
}

func (s *Store) chatIDs(ctx context.Context, provider string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM chats WHERE provider=?", provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) HasChat(provider, id string) (bool, error) {
	var exists bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM chats WHERE provider=? AND id=?)", provider, id).Scan(&exists)
	return exists, err
}

// Reply references never cross a chat or account, even when two services
// reuse a native ID. Prefer the provider's snapshot over the fallback join.
var messageColumns = `m.id,m.chat,m.sender,m.body,m.ts,m.outgoing,m.sender_id,m.native_chat,m.native_order,m.edited,m.unsupported_kind,
    m.reply_id,COALESCE(NULLIF(m.reply_sender,''),q.sender,''),COALESCE(NULLIF(m.reply_body,''),NULLIF(q.body,''),` +
	unsupportedPreviewSQL("q") + `,qa.label,''),COALESCE(q.sender_id,''),COALESCE(a.metadata,''),COALESCE(rx.summary,'')`

func unsupportedPreviewSQL(alias string) string {
	return "CASE WHEN " + alias + ".unsupported_kind<>'' THEN '" + unsupportedMessagePreview + "' END"
}

const joinQuote = ` LEFT JOIN messages q ON q.provider=m.provider AND q.chat=m.chat AND q.id=m.reply_id
    LEFT JOIN attachments a ON a.provider=m.provider AND a.chat=m.chat AND a.id=m.id
    LEFT JOIN reaction_state rx ON rx.provider=m.provider AND rx.chat=m.chat AND rx.id=m.id
    LEFT JOIN attachments qa ON qa.provider=m.provider AND qa.chat=m.chat AND qa.id=m.reply_id `

// Both subqueries are uncorrelated and use the full conversation's partial
// indexes, so a historical page cannot create a second pair of markers.
const markerColumns = `,NULL,
    m.outgoing=1 AND m.id=(SELECT id FROM messages WHERE provider=?1 AND chat=?2 AND outgoing=1
        ORDER BY ts DESC,native_order DESC,rowid DESC LIMIT 1),
    CASE WHEN m.peer_read_at<>0 AND m.id=(SELECT id FROM messages WHERE provider=?1 AND chat=?2 AND outgoing=1 AND peer_read_at<>0
        ORDER BY ts DESC,native_order DESC,rowid DESC LIMIT 1) THEN m.peer_read_at ELSE 0 END`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var metadata, reactions, unsupportedKind string
	var ref []byte
	var quote Quote
	err := row.Scan(&m.ID, &m.ChatID, &m.Sender, &m.Text, &m.Time, &m.Outgoing, &m.SenderID, &m.NativeChatID, &m.Sequence, &m.Edited, &unsupportedKind,
		&quote.ID, &quote.Sender, &quote.Text, &quote.SenderID, &metadata, &reactions, &ref, &m.LastSent, &m.LastReadAt)
	if unsupportedKind != "" {
		m.Unsupported = &UnsupportedMessage{Kind: unsupportedKind}
	}
	if err == nil && reactions != "" {
		if err = json.Unmarshal([]byte(reactions), &m.Reactions); err != nil {
			return Message{}, err
		}
	}
	if err == nil && metadata != "" {
		m.Media = &Media{}
		if err = json.Unmarshal([]byte(metadata), m.Media); err != nil {
			return Message{}, err
		}
		m.Media.Ref = ref
	}
	if quote.ID != "" {
		m.ReplyTo = &quote
	}
	if !m.Outgoing {
		m.AvatarID = m.SenderID
	}
	return m, err
}

// Resolve native routing metadata locally, never from client-supplied text.
func (s *Store) message(provider, chat, id string) (Message, error) {
	m, err := scanMessage(s.db.QueryRow("SELECT "+messageColumns+",a.ref,0,0 FROM messages m"+joinQuote+
		"WHERE m.provider=? AND m.chat=? AND m.id=?", provider, chat, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, errors.New("Messaggio non trovato nella conversazione")
	}
	return m, err
}

func (s *Store) Messages(provider, id string) ([]Message, error) {
	rows, err := s.db.Query("SELECT "+messageColumns+markerColumns+" FROM messages m"+joinQuote+`
        WHERE m.rowid IN (SELECT rowid FROM messages WHERE provider=?1 AND chat=?2
            ORDER BY ts DESC,native_order DESC,rowid DESC LIMIT 200)
        ORDER BY m.ts,m.native_order,m.rowid`, provider, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

// BindAccount prevents a newly paired account from reusing another account's inbox.
func (s *Store) BindAccount(provider, id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT OR IGNORE INTO accounts VALUES(?,?)", provider, id); err != nil {
		return err
	}
	var saved string
	if err = tx.QueryRow("SELECT native_id FROM accounts WHERE provider=?", provider).Scan(&saved); err != nil {
		return err
	}
	if saved != id {
		return errors.New("Questa cache appartiene a un altro account. Avvia un nuovo profilo con CHAPP_DATA_DIR.")
	}
	return tx.Commit()
}
