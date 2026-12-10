package discord

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestRESTRejectsExpiredAndRestrictedSessions(t *testing.T) {
	for _, tc := range []struct {
		code int
		want error
	}{{401, errUnauthorized}, {403, errRestricted}, {429, errSlowDown}} {
		api := apiClient{http: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "local-secret" || r.URL.String() != "https://discord.com/api/v10/users/@me/relationships" {
				t.Fatal("unexpected request")
			}
			return response(tc.code, "do not log this"), nil
		})}}
		_, err := api.friend(context.Background(), "local-secret", "2")
		if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "log this") {
			t.Fatal(err)
		}
	}
}
