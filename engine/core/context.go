package core

import (
	"context"
	"errors"
)

// messagesAround loads a bounded slice of local history, without changing
// unread markers. Match the (time, native order, rowid) order of Messages.
func (s *Store) messagesAround(ctx context.Context, provider, chat, target string) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `
        WITH anchor AS (
            SELECT ts,native_order,rowid AS seq FROM messages
            WHERE provider=?1 AND chat=?2 AND id=?3
        ), preceding AS (
            SELECT rowid AS seq FROM messages
            WHERE provider=?1 AND chat=?2
              AND (ts,native_order,rowid)<(SELECT ts,native_order,seq FROM anchor)
            ORDER BY ts DESC,native_order DESC,rowid DESC LIMIT 100
        ), following AS (
            SELECT rowid AS seq FROM messages
            WHERE provider=?1 AND chat=?2
              AND (ts,native_order,rowid)>(SELECT ts,native_order,seq FROM anchor)
            ORDER BY ts,native_order,rowid LIMIT 100
        )
        SELECT `+messageColumns+markerColumns+" FROM messages m"+joinQuote+`
        WHERE m.rowid IN (SELECT seq FROM preceding UNION ALL SELECT seq FROM anchor UNION ALL SELECT seq FROM following)
        ORDER BY m.ts,m.native_order,m.rowid`, provider, chat, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := make([]Message, 0, 201)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(messages) == 0 {
		return nil, errors.New("Messaggio originale non disponibile nella cronologia locale")
	}
	return messages, nil
}
