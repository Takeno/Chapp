package discord

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"chapp/core"
)

const confirmedFriend = `[{"id":"2","type":1}]`

func TestUploadMediaWithReply(t *testing.T) {
	calls := 0
	p := fixtureDM(t, readyFixture, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "synthetic" || r.URL.Host != "discord.com" {
			t.Fatal("bad destination")
		}
		if calls == 1 && r.Method == "GET" && r.URL.Path == "/api/v10/users/@me/relationships" {
			return response(200, confirmedFriend), nil
		}
		if calls != 2 || r.Method != "POST" || r.URL.Path != "/api/v10/channels/10/messages" || r.ContentLength <= 6 {
			t.Fatal("bad request", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		f, h, err := r.FormFile("files[0]")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil || string(data) != "GIF89a" || h.Filename != "demo.gif" || h.Header.Get("Content-Type") != "image/gif" {
			t.Fatal(h, err)
		}
		var body struct {
			Content     string
			Allowed     struct{ Parse []string } `json:"allowed_mentions"`
			Ref         map[string]string        `json:"message_reference"`
			Attachments []struct {
				ID       int
				Filename string
			}
		}
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &body); err != nil || body.Content != "ciao" || body.Allowed.Parse == nil || len(body.Allowed.Parse) != 0 || body.Ref["message_id"] != "100" || body.Ref["channel_id"] != "10" || len(body.Attachments) != 1 || body.Attachments[0].ID != 0 || body.Attachments[0].Filename != "demo.gif" {
			t.Fatal(body, err)
		}
		return response(200, `{"id":"105","channel_id":"10","author":{"id":"1"},"attachments":[{"id":"300","filename":"demo.gif","content_type":"image/gif","size":6,"url":"https://cdn.discordapp.com/attachments/10/300/demo.gif?sig=secret"}],"content":"ciao"}`), nil
	})
	got, err := p.SendMedia(t.Context(), "10", "ciao", core.Media{Name: "demo.gif", MIME: "image/gif"}, []byte("GIF89a"), &core.Message{ID: "100", ChatID: "10"})
	if err != nil || calls != 2 || !got.Outgoing || got.Media == nil || !got.Media.Animated || string(got.Media.Ref) != "a:300" {
		t.Fatal(got, err)
	}
}

func TestUploadRequiresConfirmedDM(t *testing.T) {
	calls := 0
	p := fixtureDM(t, readyFixture, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" {
			t.Fatal("upload after revocation")
		}
		return response(200, "[]"), nil
	})
	for _, chat := range []string{"11", "12", "10"} {
		if _, err := p.SendMedia(t.Context(), chat, "", core.Media{Name: "file.pdf", MIME: "application/pdf"}, []byte("pdf"), nil); !errors.Is(err, errNoFriend) {
			t.Fatal(chat, err)
		}
	}
	if calls != 1 || p.AllowsChat("10") {
		t.Fatal("missing revocation")
	}
}

func TestDiscordNativeStickerReusesID(t *testing.T) {
	calls := 0
	p := fixtureDM(t, readyFixture, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 && r.Method == "GET" {
			return response(200, confirmedFriend), nil
		}
		var body struct {
			Stickers []string `json:"sticker_ids"`
		}
		if r.Method != "POST" || r.URL.Path != "/api/v10/channels/10/messages" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Stickers) != 1 || body.Stickers[0] != "777" {
			t.Fatal("invalid sticker request")
		}
		return response(200, `{"id":"105","channel_id":"10","author":{"id":"1"},"sticker_items":[{"id":"777","name":"Wink","format_type":1}]}`), nil
	})
	src := core.Message{ID: "103", ChatID: "10", Media: &core.Media{Kind: "sticker", Ref: []byte("s:1:../7")}}
	if _, err := p.SendSticker(t.Context(), src); err == nil || calls != 0 {
		t.Fatal("unsafe reference")
	}
	src.Media.Ref = []byte("s:1:777")
	msg, err := p.SendSticker(t.Context(), src)
	if err != nil || !msg.Outgoing || nativeStickerID(msg.Media) != "777" || calls != 2 {
		t.Fatal(msg, err)
	}
}

func TestDiscordUploadTooLarge(t *testing.T) {
	for _, status := range []int{400, 413} {
		p := fixtureDM(t, readyFixture, func(r *http.Request) (*http.Response, error) {
			if r.Method == "GET" {
				return response(200, confirmedFriend), nil
			}
			return response(status, `{"code":40005}`), nil
		})
		if _, err := p.SendMedia(t.Context(), "10", "", core.Media{Name: "test.txt", MIME: "text/plain"}, []byte("x"), nil); !errors.Is(err, errUploadSize) {
			t.Fatal(err)
		}
	}
}
