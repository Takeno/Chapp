package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"chapp/core/internal/emoji"
)

// One small projection per message lets both timeline queries load counts in
// their existing SELECT. Only delta-based services need private actor records.
const reactionSchema = `
CREATE TABLE IF NOT EXISTS early_reactions (
    seq INTEGER PRIMARY KEY, provider TEXT, chat TEXT, id TEXT,
    payload BLOB NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX IF NOT EXISTS early_reaction_target ON early_reactions(provider,chat,id);
CREATE TABLE IF NOT EXISTS reaction_state (
    provider TEXT, chat TEXT, id TEXT, summary TEXT NOT NULL, observed_ns INTEGER NOT NULL,
    PRIMARY KEY(provider,chat,id),
    FOREIGN KEY(provider,chat,id) REFERENCES messages(provider,chat,id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS reaction_actors (
    provider TEXT, chat TEXT, id TEXT, actor TEXT, emoji TEXT NOT NULL, timestamp_ms INTEGER NOT NULL,
    PRIMARY KEY(provider,chat,id,actor),
    FOREIGN KEY(provider,chat,id) REFERENCES messages(provider,chat,id) ON DELETE CASCADE
);`

type reactionCounts map[string]Reaction

func (counts reactionCounts) adjust(value string, delta int, mine bool) {
	if value == "" {
		return
	}
	r := counts[value]
	r.Emoji = value
	r.Count += delta
	if mine {
		r.Mine = delta > 0
	}
	if r.Count <= 0 {
		delete(counts, value)
	} else {
		counts[value] = r
	}
}

func (counts reactionCounts) ordered() []Reaction {
	list := make([]Reaction, 0, len(counts))
	for _, item := range counts {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Emoji < list[j].Emoji })
	return list
}

func (u ReactionUpdate) totals(previous reactionCounts) reactionCounts {
	next := reactionCounts{}
	for _, item := range u.Summary {
		value := emoji.Canonical(item.Emoji)
		if value == "" || item.Count <= 0 {
			continue
		}
		entry := next[value]
		entry.Emoji = value
		entry.Count += item.Count
		entry.Mine = entry.Mine || item.Mine || (u.KeepMine && previous[value].Mine)
		next[value] = entry
	}
	return next
}

// Remember removals too. A late history batch must not resurrect a reaction.
func (u ReactionUpdate) applyActor(tx *sql.Tx, provider string, counts reactionCounts) (bool, error) {
	value := emoji.Canonical(u.Emoji)
	if (value == "" && u.Emoji != "") || (!u.Mine && u.ActorID == "") || u.TimestampMS < 0 {
		return false, nil
	}
	actor := u.ActorID
	if u.Mine {
		actor = "" // One slot for all linked devices.
	}
	// When a service resolves a temporary address, collapse both identities.
	// Preserve the newer reaction even if the mapping came from old history.
	merged := false
	if !u.Mine && u.ActorAlias != "" && u.ActorAlias != actor {
		var old string
		var at int64
		err := tx.QueryRow(`DELETE FROM reaction_actors WHERE provider=? AND chat=? AND id=? AND actor=?
			RETURNING emoji,timestamp_ms`, provider, u.ChatID, u.MessageID, u.ActorAlias).Scan(&old, &at)
		if err == nil {
			merged = true
			counts.adjust(old, -1, false)
			if at > u.TimestampMS || (at == u.TimestampMS && old == "") {
				value, u.TimestampMS = old, at
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	var previous string
	var timestamp int64
	err := tx.QueryRow(`SELECT emoji,timestamp_ms FROM reaction_actors
	    WHERE provider=? AND chat=? AND id=? AND actor=?`, provider, u.ChatID, u.MessageID, actor).Scan(&previous, &timestamp)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if timestamp > 0 && (u.TimestampMS < timestamp || (u.TimestampMS == timestamp && (previous == "" || value != ""))) {
		return merged, nil
	}
	if !u.Mine || u.TimestampMS > 0 {
		if _, err := tx.Exec(`INSERT INTO reaction_actors(provider,chat,id,actor,emoji,timestamp_ms)
		    VALUES(?,?,?,?,?,?) ON CONFLICT(provider,chat,id,actor) DO UPDATE SET
		    emoji=excluded.emoji,timestamp_ms=excluded.timestamp_ms`, provider, u.ChatID, u.MessageID, actor, value, u.TimestampMS); err != nil {
			return false, err
		}
	}
	if u.Mine {
		// This is a replacement, including if another client selected multiple
		// standard emoji on a service whose summary allows it.
		for key, r := range counts {
			if r.Mine {
				counts.adjust(key, -1, true)
			}
		}
	} else {
		counts.adjust(previous, -1, false)
	}
	counts.adjust(value, 1, u.Mine)
	return true, nil
}

func applyReactions(tx *sql.Tx, event Event) (bool, error) {
	changed := false
	if m := event.Message; m != nil && !event.EditOnly && m.ChatID != "" && m.ID != "" {
		early, err := takeEarlyReactions(tx, event.Provider, m)
		if err != nil {
			return false, err
		}
		for _, update := range early {
			if _, err := applyReaction(tx, event.Provider, update, false); err != nil {
				return false, err
			}
		}
	}
	for _, u := range event.Reactions {
		if u.ChatID == "" || u.MessageID == "" {
			continue
		}
		if m := event.Message; m != nil && (u.ChatID != m.ChatID || u.MessageID != m.ID) {
			continue
		}
		updated, err := applyReaction(tx, event.Provider, u, event.History)
		if err != nil {
			return false, err
		}
		changed = changed || updated
	}
	return changed, nil
}

func applyReaction(tx *sql.Tx, provider string, u ReactionUpdate, history bool) (bool, error) {
	var raw string
	var observed int64
	err := tx.QueryRow(`SELECT COALESCE(r.summary,'[]'),COALESCE(r.observed_ns,0)
	    FROM messages m LEFT JOIN reaction_state r ON r.provider=m.provider AND r.chat=m.chat AND r.id=m.id
	    WHERE m.provider=? AND m.chat=? AND m.id=?`, provider, u.ChatID, u.MessageID).Scan(&raw, &observed)
	if errors.Is(err, sql.ErrNoRows) {
		if history || (!u.AsOf.IsZero() && !u.StageEarly) {
			return false, nil
		}
		return false, stageEarlyReaction(tx, provider, u)
	}
	if err != nil {
		return false, err
	}
	if u.Summary != nil && !u.AsOf.IsZero() && observed > u.AsOf.UnixNano() {
		return false, nil
	}
	var items []Reaction
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return false, err
	}
	counts := make(reactionCounts, len(items))
	for _, item := range items {
		counts[item.Emoji] = item
	}
	if u.Summary != nil {
		counts = u.totals(counts)
	} else if accepted, err := u.applyActor(tx, provider, counts); !accepted || err != nil {
		return false, err
	}
	data, err := json.Marshal(counts.ordered())
	if err != nil {
		return false, err
	}
	changed := string(data) != raw
	if !changed && history && u.AsOf.IsZero() {
		return false, nil
	}
	at := time.Now()
	if !u.AsOf.IsZero() {
		at = u.AsOf
	}
	if _, err := tx.Exec(`INSERT INTO reaction_state(provider,chat,id,summary,observed_ns)
	    VALUES(?,?,?,?,?) ON CONFLICT(provider,chat,id) DO UPDATE SET
	    summary=excluded.summary,observed_ns=excluded.observed_ns`, provider, u.ChatID, u.MessageID, string(data), at.UnixNano()); err != nil {
		return false, err
	}
	if changed {
		_, err = tx.Exec("UPDATE chats SET revision=revision+1 WHERE provider=? AND id=?", provider, u.ChatID)
	}
	return changed, err
}

// A live update can beat an outgoing send confirmation or an initial history
// page. Retain at most 512 updates for a day, without creating placeholder chats.
func stageEarlyReaction(tx *sql.Tx, provider string, u ReactionUpdate) error {
	if u.AsOf.IsZero() {
		u.AsOf = time.Now()
	}
	payload, err := json.Marshal(u)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO early_reactions(provider,chat,id,payload) VALUES(?,?,?,?)`, provider, u.ChatID, u.MessageID, payload); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM early_reactions WHERE created<unixepoch()-86400
		OR seq <= (SELECT max(seq)-512 FROM early_reactions)`)
	return err
}

func takeEarlyReactions(tx *sql.Tx, provider string, m *Message) ([]ReactionUpdate, error) {
	rows, err := tx.Query(`SELECT payload FROM early_reactions WHERE provider=? AND chat=? AND id=?
	    AND created>=unixepoch()-86400 ORDER BY seq`, provider, m.ChatID, m.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ReactionUpdate
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var u ReactionUpdate
		if err := json.Unmarshal(raw, &u); err != nil {
			return nil, err
		}
		result = append(result, u)
	}
	if err := rows.Err(); err != nil || len(result) == 0 {
		return nil, err
	}
	_, err = tx.Exec("DELETE FROM early_reactions WHERE provider=? AND chat=? AND id=?", provider, m.ChatID, m.ID)
	return result, err
}
