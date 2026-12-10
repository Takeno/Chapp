package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"

	"chapp/core"
)

func TestDiscordMediaMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, payload, kind, mime, filename string
		animated                            bool
	}{
		{"image", `"attachments":[{"id":"30","filename":"staff photo.png","url":"https://cdn.discordapp.com/attachments/10/30/staff%20photo.png?ex=dead&is=beef&hm=secret","size":12}]`, "image", "image/png", "staff photo.png", false},
		{"video", `"attachments":[{"id":"30","filename":"first.mp4","content_type":"video/mp4","url":"https://cdn.discordapp.com/attachments/10/30/first.mp4","size":12},{"id":"31","filename":"other.png","url":"https://cdn.discordapp.com/attachments/10/31/other.png"}]`, "video", "video/mp4", "first.mp4", false},
		{"voice", `"attachments":[{"id":"30","filename":"voice-message.ogg","url":"https://cdn.discordapp.com/attachments/10/30/voice-message.ogg","content_type":"audio/ogg; codecs=opus","size":12}]`, "audio", "audio/ogg", "voice-message.ogg", false},
		{"document", `"attachments":[{"id":"30","filename":"report.pdf","url":"https://cdn.discordapp.com/attachments/10/30/report.pdf","size":12}]`, "document", "application/pdf", "report.pdf", false},
		{"gif attachment", `"attachments":[{"id":"30","filename":"cat.gif","url":"https://cdn.discordapp.com/attachments/10/30/cat.gif","size":12}]`, "image", "image/gif", "cat.gif", true},
		{"gifv", `"embeds":[{"type":"gifv","video":{"url":"https://untrusted.example/original.mp4","proxy_url":"https://images-ext-1.discordapp.net/external/Wu8k1nHgBgkD2pQ9Vf1M2C0JXzsPwS6fTeOmipJ1nWk/https/media.tenor.com/a/cat.mp4"}}]`, "video", "video/mp4", "cat.mp4", true},
		{"gifv with format path", `"embeds":[{"type":"gifv","video":{"proxy_url":"https://images-ext-2.discordapp.net/external/Wu8k1nHgBgkD2pQ9Vf1M2C0JXzsPwS6fTeOmipJ1nWk/https/media.tenor.com/a/cat/mp4"}}]`, "video", "video/mp4", "GIF.mp4", true},
		{"GIF link preview", `"embeds":[{"type":"image","thumbnail":{"proxy_url":"https://media.discordapp.net/external/Wu8k1nHgBgkD2pQ9Vf1M2C0JXzsPwS6fTeOmipJ1nWk/https/media.tenor.com/a/cat.gif"}}]`, "image", "image/gif", "cat.gif", true},
		{"png sticker", `"sticker_items":[{"id":"30","name":"wave","format_type":1}]`, "sticker", "image/png", "wave.png", false},
		{"apng sticker", `"sticker_items":[{"id":"30","name":"wave","format_type":2}]`, "sticker", "image/apng", "wave.png", true},
		{"lottie sticker", `"sticker_items":[{"id":"30","name":"wave","format_type":3}]`, "sticker", "application/json", "wave.json", true},
		{"gif sticker", `"sticker_items":[{"id":"30","name":"wave","format_type":4}]`, "sticker", "image/gif", "wave.gif", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m message
			if err := json.Unmarshal([]byte(`{"id":"20","channel_id":"10","content":"caption",`+tc.payload+`}`), &m); err != nil {
				t.Fatal(err)
			}
			got := m.media()
			if got == nil || got.Kind != tc.kind || got.MIME != tc.mime || got.Name != tc.filename || got.Animated != tc.animated || got.Version == "" {
				t.Fatalf("media = %+v", got)
			}
			if len(got.Ref) == 0 || bytes.Contains(got.Ref, []byte("secret")) || bytes.Contains(got.Ref, []byte("https:")) {
				t.Fatal("expected an opaque attachment reference")
			}
			if tc.kind == "sticker" && nativeStickerID(got) != "30" {
				t.Fatal("sticker identity missing")
			}
		})
	}
}

func TestDiscordMediaRejectsUnexpectedOriginsAndPaths(t *testing.T) {
	for _, raw := range []string{
		"http://cdn.discordapp.com/attachments/10/30/a.png",
		"https://cdn.discordapp.com.example/attachments/10/30/a.png",
		"https://cdn.discordapp.com:443/attachments/10/30/a.png",
		"https://token@cdn.discordapp.com/attachments/10/30/a.png",
		"https://cdn.discordapp.com/attachments/99/30/a.png",
		"https://cdn.discordapp.com/attachments/10/31/a.png",
		"https://cdn.discordapp.com/attachments/10/99/30/a.png",
		"https://cdn.discordapp.com/attachments/10/30/%2e%2e",
		"https://cdn.discordapp.com/attachments/10/30/a%2fb.png",
		"https://cdn.discordapp.com/attachments/10/30/a%5cb.png",
		"https://cdn.discordapp.com/attachments/10/30/a.png#part",
	} {
		m := message{ID: "20", ChannelID: "10", Attachments: []attachment{{ID: "30", Filename: "a.png", URL: raw}}}
		if media := m.media(); media != nil {
			t.Errorf("unexpected media for %s", raw)
		}
	}
	m := message{ID: "20", ChannelID: "10", Embeds: []embed{{Type: "gifv", Video: embedAsset{ProxyURL: "https://media.tenor.com/a/cat.mp4"}}}}
	if m.media() != nil {
		t.Fatal("accepted an origin URL as a Discord proxy")
	}
}

func TestDiscordDownloadUsesFreshMessageAndCredentialFreeCDN(t *testing.T) {
	const expired = "https://cdn.discordapp.com/attachments/10/30/cat.gif?ex=1&is=1&hm=expired"
	const fresh = "https://cdn.discordapp.com/attachments/10/30/cat.gif?ex=ffffffff&is=1&hm=fresh"
	initial := discordTestMediaMessage(expired)
	updated := discordTestMediaMessage(fresh)
	if first, second := initial.media(), updated.media(); !bytes.Equal(first.Ref, second.Ref) || first.Version != second.Version {
		t.Fatal("rotating CDN signatures changed the attachment identity")
	}
	p := discordMediaTestProvider(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://discord.com/api/v10/channels/10/messages?limit=1&around=20":
			if r.Header.Get("Authorization") != "local-secret" || r.Method != http.MethodGet {
				t.Fatal("unauthenticated message refresh")
			}
			return response(http.StatusOK, discordMediaResponse("2", "10", fresh)), nil
		case fresh:
			if r.Header.Get("Authorization") != "" || len(r.Cookies()) != 0 {
				t.Fatal("credentials sent to CDN")
			}
			return response(http.StatusOK, "GIF89a-test"), nil
		default:
			t.Fatalf("unexpected fetch of %s", r.URL)
			return nil, nil
		}
	})
	data, err := p.DownloadMedia(t.Context(), core.Message{ID: "20", ChatID: "10", SenderID: "2", Media: initial.media()})
	if err != nil || string(data) != "GIF89a-test" {
		t.Fatalf("download = %q, %v", data, err)
	}
}

func TestDiscordDownloadRejectsUnrelatedResultsAndRedirects(t *testing.T) {
	const signed = "https://cdn.discordapp.com/attachments/10/30/cat.gif?hm=fresh"
	for _, tc := range []struct {
		name, author, channel, asset string
		redirect                     bool
	}{
		{"unexpected author", "3", "10", signed, false},
		{"unexpected channel", "2", "11", signed, false},
		{"unexpected attachment", "2", "10", "https://cdn.discordapp.com/attachments/10/31/cat.gif", false},
		{"redirect", "2", "10", signed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := discordMediaTestProvider(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case "https://discord.com/api/v10/channels/10/messages?limit=1&around=20":
					return response(http.StatusOK, discordMediaResponse(tc.author, tc.channel, tc.asset)), nil
				case signed:
					if tc.redirect {
						return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://untrusted.example/bait.gif"}}, Body: http.NoBody}, nil
					}
				}
				t.Fatalf("unexpected fetch of %s", r.URL)
				return nil, nil
			})
			data, err := p.DownloadMedia(t.Context(), core.Message{ID: "20", ChatID: "10", SenderID: "2", Media: discordTestMediaMessage(signed).media()})
			if err == nil || data != nil {
				t.Fatalf("download = %q, %v", data, err)
			}
		})
	}
}

func TestDiscordDownloadRetriesAnExpiredSignature(t *testing.T) {
	const old = "https://cdn.discordapp.com/attachments/10/30/cat.gif?hm=old"
	const refreshed = "https://cdn.discordapp.com/attachments/10/30/cat.gif?hm=refreshed"
	attachmentURL := old
	messageReads := 0
	p := discordMediaTestProvider(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://discord.com/api/v10/channels/10/messages?limit=1&around=20":
			messageReads++
			return response(http.StatusOK, discordMediaResponse("2", "10", attachmentURL)), nil
		case old:
			attachmentURL = refreshed
			return response(http.StatusForbidden, ""), nil
		case refreshed:
			return response(http.StatusOK, "GIF89a-test"), nil
		default:
			t.Fatalf("unexpected fetch of %s", r.URL)
			return nil, nil
		}
	})
	data, err := p.DownloadMedia(t.Context(), core.Message{ID: "20", ChatID: "10", Media: discordTestMediaMessage(old).media()})
	if err != nil || string(data) != "GIF89a-test" || messageReads != 2 {
		t.Fatalf("download = %q, %v, message reads = %d", data, err, messageReads)
	}
}

func TestDiscordDownloadUsesStickerCDNFormats(t *testing.T) {
	for _, tc := range []struct {
		format int
		asset  string
	}{
		{1, "https://cdn.discordapp.com/stickers/30.png"},
		{2, "https://cdn.discordapp.com/stickers/30.png"},
		{3, "https://cdn.discordapp.com/stickers/30.json"},
		{4, "https://media.discordapp.net/stickers/30.gif"},
	} {
		t.Run(tc.asset, func(t *testing.T) {
			stickerItem := sticker{ID: "30", Name: "Wave", Format: tc.format}
			m := message{ID: "20", ChannelID: "10", Author: user{ID: "2"}, Stickers: []sticker{stickerItem}}
			payload, err := json.Marshal([]message{m})
			if err != nil {
				t.Fatal(err)
			}
			p := discordMediaTestProvider(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case "https://discord.com/api/v10/channels/10/messages?limit=1&around=20":
					return response(http.StatusOK, string(payload)), nil
				case tc.asset:
					if r.Header.Get("Authorization") != "" || len(r.Cookies()) != 0 {
						t.Fatal("credentials sent to sticker CDN")
					}
					return response(http.StatusOK, "sticker-data"), nil
				default:
					t.Fatalf("unexpected fetch of %s", r.URL)
					return nil, nil
				}
			})
			data, err := p.DownloadMedia(t.Context(), core.Message{ID: "20", ChatID: "10", Media: m.media()})
			if err != nil || string(data) != "sticker-data" {
				t.Fatalf("download = %q, %v", data, err)
			}
		})
	}
}

func TestDiscordDownloadsGIFVFromTheProxy(t *testing.T) {
	const proxy = "https://images-ext-1.discordapp.net/external/Wu8k1nHgBgkD2pQ9Vf1M2C0JXzsPwS6fTeOmipJ1nWk/https/media.tenor.com/a/cat.mp4"
	payload := fmt.Sprintf(`[{"id":"20","channel_id":"10","author":{"id":"2"},"embeds":[{"type":"gifv","video":{"url":"https://untrusted.example/cat.mp4","proxy_url":%q}}]}]`, proxy)
	var messages []message
	if err := json.Unmarshal([]byte(payload), &messages); err != nil {
		t.Fatal(err)
	}
	p := discordMediaTestProvider(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://discord.com/api/v10/channels/10/messages?limit=1&around=20":
			return response(http.StatusOK, payload), nil
		case proxy:
			if r.Header.Get("Authorization") != "" || len(r.Cookies()) != 0 {
				t.Fatal("credentials sent to the GIF proxy")
			}
			return response(http.StatusOK, "video-data"), nil
		default:
			t.Fatalf("unexpected fetch of %s", r.URL)
			return nil, nil
		}
	})
	data, err := p.DownloadMedia(t.Context(), core.Message{ID: "20", ChatID: "10", Media: messages[0].media()})
	if err != nil || string(data) != "video-data" {
		t.Fatalf("download = %q, %v", data, err)
	}
}

func TestDiscordDownloadCapsUnknownLength(t *testing.T) {
	const signed = "https://cdn.discordapp.com/attachments/10/30/cat.gif"
	p := discordMediaTestProvider(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "discord.com" {
			return response(http.StatusOK, discordMediaResponse("2", "10", signed)), nil
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			Body:          io.NopCloser(io.LimitReader(repeatedDiscordMediaBytes{}, core.MaxMediaBytes+10)),
			ContentLength: -1,
		}, nil
	})
	data, err := p.DownloadMedia(t.Context(), core.Message{ID: "20", ChatID: "10", SenderID: "2", Media: discordTestMediaMessage(signed).media()})
	if err == nil || data != nil {
		t.Fatal("accepted an oversized response with no content length")
	}
}

type repeatedDiscordMediaBytes struct{}

func (repeatedDiscordMediaBytes) Read(buf []byte) (int, error) {
	return len(buf), nil
}

func discordTestMediaMessage(rawURL string) message {
	return message{ID: "20", ChannelID: "10", Attachments: []attachment{{ID: "30", Filename: "cat.gif", Size: 11, URL: rawURL}}}
}

func discordMediaResponse(author, channel, rawURL string) string {
	return fmt.Sprintf(`[{"id":"20","channel_id":%q,"author":{"id":%q},"attachments":[{"id":"30","filename":"cat.gif","size":11,"url":%q}]}]`, channel, author, rawURL)
}

func discordMediaTestProvider(t *testing.T, mediaRequest roundTrip) *Provider {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })
	p := New(t.TempDir())
	p.live = &session{
		ctx: ctx, token: "local-secret", invalidate: cancel, emit: func(core.Event) {},
		dir: roster{User: user{ID: "1"}, Relationships: []relation{{ID: "2", Type: 1}}, Channels: []channel{{ID: "10", Type: 1, RecipientIDs: []string{"2"}}}}.directory(),
	}
	p.api.http = &http.Client{Transport: mediaRequest, Jar: discordMediaTestCookies{}}
	return p
}

type discordMediaTestCookies struct{}

func (discordMediaTestCookies) SetCookies(*url.URL, []*http.Cookie) {}

func (discordMediaTestCookies) Cookies(u *url.URL) []*http.Cookie {
	if u.Host != "discord.com" {
		return []*http.Cookie{{Name: "unexpected", Value: "secret"}}
	}
	return nil
}
