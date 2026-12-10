package core

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWhatsAppStickerMessagePreviewAndCache(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	media := &Media{Kind: "sticker", Name: "sticker.webp", MIME: "image/webp", Ref: []byte("private-ref")}
	m := Message{ID: "one", ChatID: "test", Time: 1, Media: media}
	if err := store.Apply(Event{Provider: "whatsapp", Message: &m}); err != nil {
		t.Fatal(err)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || chats[0].Preview != "Sticker" {
		t.Fatal(chats, err)
	}
	if !strings.HasSuffix(store.mediaPath("whatsapp", m), ".webp") {
		t.Fatal("wrong suffix")
	}
	media.Animated = true
	media.MIME = "application/was"
	media.Name = "sticker.was"
	m.ID = "two"
	m.Time = 2
	if err := store.Apply(Event{Provider: "whatsapp", Message: &m}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Messages("whatsapp", "test")
	if err != nil || len(rows) != 2 || rows[0].Media.Animated || !rows[1].Media.Animated || rows[1].preview("whatsapp") != "Sticker animato" {
		t.Fatal(rows, err)
	}
	raw, _ := json.Marshal(rows)
	if !bytes.Contains(raw, []byte(`"animated":true`)) || bytes.Contains(raw, []byte("private-ref")) {
		t.Fatal(string(raw))
	}
	if filepath.Ext(store.mediaPath("whatsapp", m)) != ".was" {
		t.Fatal("lost original sticker format")
	}
}

func TestStickerPreviewPreservesArchiveAndRejectsUnsafeEntries(t *testing.T) {
	for _, tt := range []struct {
		name, content string
		valid         bool
	}{
		{"animation/animation.json", `{"w":512}`, true},
		{"../animation.json", `{}`, false},
		{"animation/animation.json", "invalid", false},
		{"animation/animation.json", strings.Repeat(" ", maxStickerJSON) + "{}", false},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "original.was")
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		f, err := w.Create(tt.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(tt.content)); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		if err = cacheMedia(path, buf.Bytes()); err != nil {
			t.Fatal(err)
		}
		media := Media{Kind: "sticker", MIME: "application/was"}
		got := cachedAttachment(path, &media)
		if got.Path != path || (got.StickerPath != "") != tt.valid {
			t.Fatal(tt.name, got)
		}
		if tt.valid {
			preview, err := os.ReadFile(got.StickerPath)
			if err != nil || string(preview) != tt.content || cachedAttachment(path, &media) != got {
				t.Fatal("invalid cached preview", err)
			}
		}
		saved, err := os.ReadFile(got.Path)
		if err != nil || !bytes.Equal(saved, buf.Bytes()) {
			t.Fatal("archive modified", err)
		}
	}
}
