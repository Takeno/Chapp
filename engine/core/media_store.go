package core

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
)

const mediaSchema = `
CREATE TABLE IF NOT EXISTS attachments (
    provider TEXT, chat TEXT, id TEXT, metadata TEXT NOT NULL, ref BLOB, label TEXT NOT NULL,
    PRIMARY KEY(provider,chat,id),
    FOREIGN KEY(provider,chat,id) REFERENCES messages(provider,chat,id) ON DELETE CASCADE
);
CREATE TRIGGER IF NOT EXISTS media_added AFTER INSERT ON attachments BEGIN
    UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
END;
CREATE TRIGGER IF NOT EXISTS media_changed AFTER UPDATE OF metadata ON attachments
WHEN old.metadata<>new.metadata BEGIN
    UPDATE chats SET revision=revision+1 WHERE provider=new.provider AND id=new.chat;
END;`

func storeMedia(tx *sql.Tx, provider string, msg Message, edited bool) error {
	media := *msg.Media
	media.Name = safeMediaName(media.Name)
	if edited && len(media.Ref) > 0 {
		digest := sha256.Sum256(media.Ref)
		media.Version = fmt.Sprintf("%x", digest[:12])
	}
	metadata, err := json.Marshal(media)
	if err != nil {
		return err
	}
	// A native echo can arrive before or after the send acknowledgement.
	// Keep the concrete reference regardless of arrival order.
	_, err = tx.Exec(`INSERT INTO attachments(provider,chat,id,metadata,ref,label)
        SELECT ?1,?2,?3,?4,?5,?6 WHERE EXISTS
          (SELECT 1 FROM messages WHERE provider=?1 AND chat=?2 AND id=?3 AND outgoing=?7)
        ON CONFLICT(provider,chat,id) DO UPDATE SET
        ref=excluded.ref,
        metadata=CASE WHEN ?8 THEN excluded.metadata ELSE attachments.metadata END,
        label=CASE WHEN ?8 THEN excluded.label ELSE attachments.label END
        WHERE length(excluded.ref)>0 AND NOT ?9 AND (?8 OR attachments.ref IS NULL OR NOT EXISTS (
           SELECT 1 FROM messages WHERE provider=?1 AND chat=?2 AND id=?3 AND edited=1))`,
		provider, msg.ChatID, msg.ID, string(metadata), media.Ref, media.label(provider), msg.Outgoing, edited, media.Provisional)
	return err
}
