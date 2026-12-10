package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mediaNetwork struct {
	Provider
	downloads, sends int
}

func (n *mediaNetwork) DownloadMedia(_ context.Context, message Message) ([]byte, error) {
	n.downloads++
	if string(message.Media.Ref) != "private-ref" {
		panic("missing private reference")
	}
	return []byte("download"), nil
}

func (n *mediaNetwork) SendMedia(_ context.Context, chat, caption string, media Media, data []byte, reply *Message) (Message, error) {
	n.sends++
	if reply == nil || reply.ID != "first" || media.Kind != "document" || string(data) != "document" {
		panic("incorrect attachment")
	}
	return Message{ChatID: chat, ID: "second", Time: 200, Outgoing: true, Text: caption, Media: &media}, nil
}

func TestMediaCacheAndNativeReference(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	source := &mediaNetwork{}
	engine := New("live", store, map[string]Provider{"net": source})
	engine.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	arrivals, _, stop := engine.SubscribeIncoming()
	defer stop()
	media := &Media{Kind: "image", Name: "../../photo.jpg", MIME: "image/jpeg", Size: 8, Ref: []byte("private-ref")}
	first := Event{Provider: "net", Message: &Message{ID: "first", ChatID: "room", Media: media, Time: 100}}
	engine.receive(first)
	engine.receive(first)
	if len(arrivals) != 1 || (<-arrivals).Text == "" {
		t.Fatal("missing or duplicate notification")
	}
	rows, err := store.Messages("net", "room")
	if err != nil || len(rows) != 1 || rows[0].Media == nil || rows[0].Media.Name != "photo.jpg" || rows[0].Text != "" {
		t.Fatal(rows, err)
	}
	payload, _ := json.Marshal(rows)
	if strings.Contains(string(payload), "private-ref") || strings.Contains(string(payload), "cHJpdmF0ZS1yZWY=") {
		t.Fatalf("reference leaked: %s", payload)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || chats[0].Unread != 1 || chats[0].Preview == "" {
		t.Fatal(chats, err)
	}
	get := func(id, want string) {
		t.Helper()
		result, err := engine.Handle(t.Context(), Request{Provider: "net", ChatID: "room", MessageID: id, Method: "media"})
		if err != nil {
			t.Fatal(err)
		}
		path := result.(mediaFile).Path
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want || !strings.HasPrefix(path, dir+"/media/") {
			t.Fatal(path, err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm()&077 != 0 {
			t.Fatal("insecure permissions")
		}
	}
	get("first", "download")
	get("first", "download")
	req := Request{Provider: "net", ChatID: "room", Method: "prepareMedia"}
	raw, err := engine.Handle(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	staged := raw.(mediaFile)
	if err := os.WriteFile(staged.Path, []byte("document"), 0600); err != nil {
		t.Fatal(err)
	}
	req.Method = "sendMedia"
	req.UploadID = staged.UploadID
	req.FileName = "demo.txt"
	req.ReplyToID = "first"
	if _, err := engine.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Handle(t.Context(), req); err == nil || source.sends != 1 {
		t.Fatal("replayed staged file")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	engine = New("live", store, map[string]Provider{"net": source})
	get("second", "document")
	get("first", "download")
	if source.downloads != 1 {
		t.Fatal("cache miss")
	}
	rows, err = store.Messages("net", "room")
	if err != nil || len(rows) != 2 || rows[1].ReplyTo == nil || rows[1].ReplyTo.Text == "" || rows[1].Media == nil || rows[1].Media.Size != 8 {
		t.Fatal(rows, err)
	}
	req.UploadID = "../inbox.sqlite3"
	if _, err = engine.Handle(t.Context(), req); err == nil {
		t.Fatal("invalid upload ID accepted")
	}
	if _, err = os.Stat(filepath.Join(dir, "inbox.sqlite3")); err != nil {
		t.Fatal(err)
	}
}

func TestMediaRejectsUntrustedOrOversizedFiles(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, kind := range []string{"link", "oversized", "empty"} {
		file, err := store.prepareMedia()
		if err != nil {
			t.Fatal(err)
		}
		switch kind {
		case "link":
			if err := os.Remove(file.Path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(store.dir, "inbox.sqlite3"), file.Path); err != nil {
				t.Fatal(err)
			}
		case "oversized":
			if err := os.Truncate(file.Path, MaxMediaBytes+1); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = store.takeUpload(file.UploadID); err == nil {
			t.Fatalf("%s accepted", kind)
		}
	}
	if _, err = store.takeUpload("../inbox.sqlite3"); err == nil {
		t.Fatal("unsafe name")
	}
}

func TestMediaSendConfirmationPreservesNativeReference(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, confirmationFirst := range []bool{true, false} {
		msg := Message{ID: "photo", ChatID: "room", Outgoing: true}
		if confirmationFirst {
			msg.ID = "file"
		}
		for _, provisional := range []bool{confirmationFirst, !confirmationFirst} {
			msg.Media = &Media{Kind: "image", Name: "photo.jpg", Ref: []byte("native")}
			if provisional {
				msg.Media.Ref = []byte("pending")
				msg.Media.Provisional = true
			}
			if err := store.Apply(Event{Provider: "net", Message: &msg}); err != nil {
				t.Fatal(err)
			}
		}
		saved, err := store.message("net", msg.ChatID, msg.ID)
		if err != nil || saved.Media == nil || string(saved.Media.Ref) != "native" {
			t.Fatalf("confirmationFirst=%v: %v, %v", confirmationFirst, saved.Media, err)
		}
	}
}

func TestReplacedMediaDoesNotReuseCachedPreview(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	msg := Message{ID: "1", ChatID: "room", SenderID: "alice", Media: &Media{Kind: "image", Name: "photo.jpg", MIME: "image/jpeg", Ref: []byte("one")}}
	if err := store.Apply(Event{Provider: "net", Message: &msg}); err != nil {
		t.Fatal(err)
	}
	oldPath := store.mediaPath("net", msg)
	msg.Media.Ref = []byte("replacement")
	if err := store.Apply(Event{Provider: "net", Message: &msg, EditOnly: true}); err != nil {
		t.Fatal(err)
	}
	saved, err := store.message("net", "room", "1")
	if err != nil || saved.Media == nil || !saved.Edited || string(saved.Media.Ref) != "replacement" || store.mediaPath("net", saved) == oldPath {
		t.Fatal(saved, err)
	}
}

func TestMediaFormats(t *testing.T) {
	for _, tt := range []struct{ name, data, kind string }{
		{"chat.jpg", "\xff\xd8\xff\x00", "image"}, {"voice.opus", "OggS\x00", "audio"},
		{"movie.mov", "\x00\x00\x00\x18ftypqt", "video"}, {"report.pdf", "%PDF-1.4", "document"},
	} {
		if got := identifyMedia(tt.name, []byte(tt.data)); got.Kind != tt.kind || got.Name != tt.name {
			t.Fatal(got)
		}
	}
}

func TestIdentifyTelegramSticker(t *testing.T) {
	const animation = `{"v":"5.5.2","tgs":1,"w":512,"h":512,"fr":60,"ip":0,"op":60,"layers":[{"ty":4}]}`
	valid := gzipMediaFixture(t, animation)
	corrupt := bytes.Clone(valid)
	corrupt[len(corrupt)-8] ^= 1
	for _, test := range []struct {
		name, filename string
		data           []byte
		sticker        bool
	}{
		{"tgs", "dance.TGS", valid, true},
		{"content detection", "attachment", valid, true},
		{"plain JSON", "dance.tgs", []byte(animation), false},
		{"gzip text", "dance.tgs", gzipMediaFixture(t, "hello"), false},
		{"truncated", "dance.tgs", valid[:len(valid)-1], false},
		{"bad checksum", "dance.tgs", corrupt, false},
		{"trailing data", "dance.tgs", append(bytes.Clone(valid), 0), false},
		{"extra gzip member", "dance.tgs", append(bytes.Clone(valid), gzipMediaFixture(t, " ")...), false},
		{"excess data", "dance.tgs", gzipMediaFixture(t, animation+strings.Repeat(" ", 4<<20)), false},
		{"long duration", "dance.tgs", gzipMediaFixture(t, strings.Replace(animation, `"op":60`, `"op":181`, 1)), false},
		{"invalid layers", "dance.tgs", gzipMediaFixture(t, strings.Replace(animation, `[{"ty":4}]`, `[0]`, 1)), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			const stickerMIME = "application/x-tgsticker"
			got := identifyMedia(test.filename, test.data)
			if (got.MIME == stickerMIME) != test.sticker || got.Kind != "document" {
				t.Fatalf("identified as %+v", got)
			}
			if test.sticker && !strings.EqualFold(filepath.Ext(got.Name), ".tgs") {
				t.Fatalf("missing .tgs extension in %q", got.Name)
			}
		})
	}
}

func TestTelegramStickerCacheKeepsPreviouslyDownloadedFile(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	msg := Message{ID: "1", ChatID: "room", Media: &Media{Kind: "document", Name: "dance.tgs", MIME: "application/x-tgsticker"}}
	if err := store.Apply(Event{Provider: "telegram", Message: &msg}); err != nil {
		t.Fatal(err)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || chats[0].Preview != "Sticker animato" {
		t.Fatalf("unexpected chat preview: %v, %v", chats, err)
	}
	if err := store.Apply(Event{Provider: "telegram", Message: &Message{
		ID: "2", ChatID: "room", Text: "reply", ReplyTo: &Quote{ID: "1"},
	}}); err != nil {
		t.Fatal(err)
	}
	reply, err := store.message("telegram", "room", "2")
	if err != nil || reply.ReplyTo == nil || reply.ReplyTo.Text != "Sticker animato" {
		t.Fatalf("unexpected quote: %v, %v", reply.ReplyTo, err)
	}
	path := store.mediaPath("telegram", msg)
	if filepath.Ext(path) != ".tgs" {
		t.Fatalf("unexpected cache path %q", path)
	}
	legacyPath := strings.TrimSuffix(path, ".tgs") + ".bin"
	if err := cacheMedia(legacyPath, []byte("old download")); err != nil {
		t.Fatal(err)
	}
	engine := New("live", store, map[string]Provider{"telegram": &mediaNetwork{}})
	result, err := engine.Handle(t.Context(), Request{Method: "media", Provider: "telegram", ChatID: "room", MessageID: "1"})
	if err != nil || result.(mediaFile).Path != legacyPath {
		t.Fatalf("missing offline cached file: %v, %v", result, err)
	}
}

func gzipMediaFixture(t *testing.T, data string) []byte {
	t.Helper()
	var output bytes.Buffer
	zip := gzip.NewWriter(&output)
	if _, err := zip.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
