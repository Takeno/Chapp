package discord

import (
	"encoding/json"
	"testing"
)

func TestOnlyConfirmedOneToOne(t *testing.T) {
	var ready roster
	if err := json.Unmarshal([]byte(`{
 "user":{"id":"1"},
 "relationships":[{"type":1,"id":"2","user":{"id":"2","username":"Ada"}},{"id":"3","type":2},{"id":"4","type":3},{"id":"5","type":4}],
 "private_channels":[
 {"id":"10","type":1,"recipient_ids":["2"]},
 {"id":"11","type":1,"recipients":[{"id":"3"}]},
 {"id":"12","type":1,"recipient_ids":["4"]},
 {"id":"13","type":1,"recipient_ids":["5"]},
 {"id":"14","type":3,"recipient_ids":["2"]},
 {"id":"15","type":1,"recipient_ids":["2","3"]},
 {"id":"16","type":1,"guild_id":"9","recipient_ids":["2"]},
 {"id":"17","type":1,"recipient_ids":["2"],"recipients":[{"id":"8"}]},
 {"id":"18","type":1,"recipient_ids":["8"]},
 {"id":"19","type":1,"recipient_ids":["1"]}]
 }`), &ready); err != nil {
		t.Fatal(err)
	}
	d := ready.directory()
	if len(d.chats()) != 1 || d.chats()[0].Title != "Ada" || d.peer("10") != "2" {
		t.Fatal(d.chats())
	}
	d.relationship(relation{ID: "2", Type: 2})
	if len(d.chats()) != 0 {
		t.Fatal("blocked user remains visible")
	}
	d.relationship(relation{ID: "8", Type: 1})
	if d.peer("18") != "8" || d.peer("17") != "" {
		t.Fatal("new friendship or conflicting channel")
	}
	d.relationship(relation{ID: "8"})
	if d.peer("18") != "" {
		t.Fatal("revoked friendship")
	}
}

func TestMessagesCannotCrossBoundaries(t *testing.T) {
	d := roster{User: user{ID: "1"}, Relationships: []relation{{ID: "2", Type: 1}}, Channels: []channel{{ID: "10", Type: 1, RecipientIDs: []string{"2"}}}}.directory()
	for _, tc := range []struct {
		author, channel, guild string
		ok                     bool
	}{{"2", "10", "", true}, {"1", "10", "", true}, {"3", "10", "", false}, {"2", "10", "7", false}, {"2", "9", "", false}} {
		m := message{ID: "123", ChannelID: tc.channel, GuildID: tc.guild, Author: user{ID: tc.author}, Content: "hello", Reference: &message{ID: "22", ChannelID: "9", Content: "private", Author: user{ID: "3"}}}
		msg, ok := d.convert(m)
		if ok != tc.ok || msg.ReplyTo != nil || ok && msg.Outgoing != (tc.author == "1") {
			t.Fatalf("%+v %+v %v", tc, msg, ok)
		}
	}
}
