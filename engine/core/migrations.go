package core

import "database/sql"

// The initial POC had no schema version. Its unread rows are still eligible for sync.
func migrateMessages(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 7 {
		return nil
	}
	// 0 means no confirmation yet, 1 queued, 2 delivered to the provider.
	if version == 1 {
		_, err = tx.Exec("ALTER TABLE messages RENAME COLUMN pending_read TO receipt_state")
	} else if version == 0 {
		_, err = tx.Exec(`
	ALTER TABLE messages ADD COLUMN sender_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE messages ADD COLUMN native_chat TEXT NOT NULL DEFAULT '';
	ALTER TABLE messages ADD COLUMN receipt_state INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX pending_receipts ON messages(provider,chat,ts) WHERE receipt_state=1;
	ALTER TABLE chats ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
`)
	}
	if err != nil {
		return err
	}
	if version < 3 {
		// Telegram backfills history newest first. Restore native order for legacy rows too.
		_, err = tx.Exec(`
    ALTER TABLE messages ADD COLUMN native_order INTEGER NOT NULL DEFAULT 0;
    UPDATE messages SET native_order=CAST(id AS INTEGER) WHERE provider='telegram' AND id NOT GLOB '*[^0-9]*';
    CREATE INDEX incoming_timeline ON messages(provider,chat,ts,native_order) WHERE outgoing=0;
    `)
		if err != nil {
			return err
		}
	}
	if version < 4 {
		_, err = tx.Exec(`
    ALTER TABLE messages ADD COLUMN edited INTEGER NOT NULL DEFAULT 0;
    DROP TRIGGER IF EXISTS message_inserted;
    CREATE TRIGGER message_inserted AFTER INSERT ON messages BEGIN
        UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
    END;
    CREATE TRIGGER message_edited AFTER UPDATE OF body,edited ON messages
        WHEN old.body<>new.body OR old.edited<>new.edited BEGIN
        UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
    END;
    `)
		if err != nil {
			return err
		}
	}
	if version < 5 {
		_, err = tx.Exec(`
    ALTER TABLE messages ADD COLUMN reply_id TEXT NOT NULL DEFAULT '';
    ALTER TABLE messages ADD COLUMN reply_sender TEXT NOT NULL DEFAULT '';
    ALTER TABLE messages ADD COLUMN reply_body TEXT NOT NULL DEFAULT '';
    CREATE TRIGGER message_quoted AFTER UPDATE OF reply_id,reply_sender,reply_body ON messages
        WHEN old.reply_id<>new.reply_id OR old.reply_sender<>new.reply_sender OR old.reply_body<>new.reply_body BEGIN
        UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
    END;
    `)
		if err != nil {
			return err
		}
	}
	if version < 6 {
		_, err = tx.Exec(`
    ALTER TABLE messages ADD COLUMN peer_read_at INTEGER NOT NULL DEFAULT 0;
    CREATE INDEX sent_timeline ON messages(provider,chat,ts,native_order) WHERE outgoing=1;
    CREATE INDEX seen_timeline ON messages(provider,chat,ts,native_order) WHERE outgoing=1 AND peer_read_at<>0;
    CREATE TRIGGER peer_read AFTER UPDATE OF peer_read_at ON messages
        WHEN old.peer_read_at<>new.peer_read_at BEGIN
        UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
    END;
    CREATE TABLE early_reads (
        provider TEXT, chat TEXT, id TEXT, read_at INTEGER NOT NULL,
        created INTEGER NOT NULL DEFAULT (unixepoch()), PRIMARY KEY(provider,chat,id)
    );
    CREATE INDEX early_reads_expiry ON early_reads(created);
    CREATE TRIGGER match_early_read AFTER INSERT ON messages
        WHEN new.outgoing=1 AND EXISTS(SELECT 1 FROM early_reads WHERE provider=new.provider AND chat=new.chat AND id=new.id) BEGIN
        UPDATE messages SET peer_read_at=(SELECT read_at FROM early_reads WHERE provider=new.provider AND chat=new.chat AND id=new.id)
            WHERE rowid=new.rowid;
        DELETE FROM early_reads WHERE provider=new.provider AND chat=new.chat AND id=new.id;
    END;
    `)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(`
    ALTER TABLE messages ADD COLUMN unsupported_kind TEXT NOT NULL DEFAULT '';
    ALTER TABLE messages ADD COLUMN unsupported_payload BLOB;
    CREATE TRIGGER message_support_changed AFTER UPDATE OF unsupported_kind ON messages
        WHEN old.unsupported_kind<>new.unsupported_kind BEGIN
        UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
    END;
    PRAGMA user_version=7;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}
