package whatsapp

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

const testAvatarURL = "https://pps.whatsapp.net/v/photo.png?signature=hidden"

type avatarTransport func(*http.Request) (*http.Response, error)

func (transport avatarTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestAvatarTargetNormalizesDirectGroupAndDeviceJIDs(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"39000000000@s.whatsapp.net", "39000000000@s.whatsapp.net"},
		{"135790:7@lid", "135790@lid"},
		{"135790:7@hosted.lid", "135790@lid"},
		{"1234567890@g.us", "1234567890@g.us"},
	} {
		if got, err := parseAvatarTarget(test.input); err != nil || got.String() != test.want {
			t.Errorf("unexpected avatar target for %s: %v, %v", test.input, got, err)
		}
	}
	for _, input := range []string{"status@broadcast", "@lid", "135790@lid@bad", "1234567890:7@g.us"} {
		if got, err := parseAvatarTarget(input); err == nil {
			t.Errorf("unexpected avatar target for %s: %v", input, got)
		}
	}
}

func TestDownloadAvatarBoundsAndMissing(t *testing.T) {
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	var wideImage bytes.Buffer
	if err := png.Encode(&wideImage, image.NewRGBA(image.Rect(0, 0, maxAvatarDimension+1, 1))); err != nil {
		t.Fatal(err)
	}
	tooLarge := append(bytes.Clone(imageBytes.Bytes()), make([]byte, 512<<10)...)
	for _, test := range []struct {
		name       string
		status     int
		body       []byte
		size       int64
		wantAvatar bool
		wantErr    bool
	}{
		{name: "photo", status: http.StatusOK, body: imageBytes.Bytes(), size: int64(imageBytes.Len()), wantAvatar: true},
		{name: "unknown length over limit", status: http.StatusOK, body: tooLarge, size: -1, wantErr: true},
		{name: "known length over limit", status: http.StatusOK, size: 512<<10 + 1, wantErr: true},
		{name: "pixel width over limit", status: http.StatusOK, body: wideImage.Bytes(), wantErr: true},
		{name: "private", status: http.StatusForbidden},
		{name: "missing", status: http.StatusNotFound},
		{name: "malformed image", status: http.StatusOK, body: []byte("<!doctype html>"), wantErr: true},
		{name: "transient failure", status: http.StatusServiceUnavailable, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: avatarTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: test.status, ContentLength: test.size, Body: io.NopCloser(bytes.NewReader(test.body)), Request: req}, nil
			})}
			data, err := downloadAvatar(context.Background(), client, testAvatarURL)
			if (err != nil) != test.wantErr || (len(data) > 0) != test.wantAvatar {
				t.Fatalf("got %d bytes and error %v", len(data), err)
			}
			if test.wantAvatar && !bytes.Equal(data, imageBytes.Bytes()) {
				t.Fatal("returned image bytes differ")
			}
		})
	}
}

func TestDownloadAvatarRejectsUnsafeTargets(t *testing.T) {
	client := &http.Client{Transport: avatarTransport(func(req *http.Request) (*http.Response, error) {
		t.Fatal("unsafe request reached the transport")
		return nil, nil
	})}
	for _, url := range []string{
		"http://pps.whatsapp.net/photo.png",
		"https://pps.whatsapp.net.attacker.example/photo.png",
		"https://pps.whatsapp.net:8443/photo.png",
		"https://username@pps.whatsapp.net/photo.png",
		"https://localhost/photo.png",
	} {
		if _, err := downloadAvatar(context.Background(), client, url); err == nil {
			t.Fatalf("accepted unsafe photo URL %s", url)
		}
	}
}

func TestDownloadAvatarDoesNotFollowUnsafeRedirect(t *testing.T) {
	client := newAvatarHTTPClient()
	client.Transport = avatarTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != testAvatarURL {
			t.Fatal("unsafe redirect reached the transport")
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {"https://localhost/photo.png?signature=hidden"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	})
	if _, err := downloadAvatar(context.Background(), client, testAvatarURL); err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatalf("unexpected redirect error %v", err)
	}
}

func TestDownloadAvatarDoesNotForwardSignedReferer(t *testing.T) {
	client := newAvatarHTTPClient()
	const destination = "https://whatsapp-cdn-shv-01-example.fbcdn.net/photo.png"
	var followed bool
	client.Transport = avatarTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == destination {
			followed = true
			if req.Header.Get("Referer") != "" {
				t.Fatal("signed URL was forwarded as a Referer")
			}
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: req}, nil
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {destination}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	})
	if _, err := downloadAvatar(context.Background(), client, testAvatarURL); err != nil || !followed {
		t.Fatalf("trusted CDN redirect not followed: %v", err)
	}
}

func TestDownloadAvatarHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Transport: avatarTransport(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	})}
	if _, err := downloadAvatar(ctx, client, testAvatarURL); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
