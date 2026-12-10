package core

import "database/sql"

// A provider may observe a read before Send returns the server-assigned ID.
// Stage those receipts until the matching outgoing row is inserted. Expire
// unmatched receipts (for example, unsupported attachments) after a day.
func applyOutgoingRead(tx *sql.Tx, provider string, read OutgoingRead) error {
	if read.ChatID == "" || read.ReadAt == 0 || read.ReadAt < -1 {
		return nil
	}
	for _, id := range read.MessageIDs {
		if id == "" {
			continue
		}
		result, err := tx.Exec(`UPDATE messages SET peer_read_at=CASE
			WHEN peer_read_at<=0 OR (?1>0 AND ?1<peer_read_at) THEN ?1 ELSE peer_read_at END
			WHERE provider=?2 AND chat=?3 AND id=?4 AND outgoing=1`, read.ReadAt, provider, read.ChatID, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 0 {
			continue
		}
		if _, err = tx.Exec("DELETE FROM early_reads WHERE created < unixepoch()-86400"); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO early_reads(provider,chat,id,read_at)
			SELECT ?1,?2,?3,?4 WHERE NOT EXISTS(SELECT 1 FROM messages WHERE provider=?1 AND chat=?2 AND id=?3)
			ON CONFLICT(provider,chat,id) DO UPDATE SET read_at=excluded.read_at
			WHERE early_reads.read_at<0 OR (excluded.read_at>0 AND excluded.read_at<early_reads.read_at)`, provider, read.ChatID, id, read.ReadAt)
		if err != nil {
			return err
		}
	}
	return nil
}
