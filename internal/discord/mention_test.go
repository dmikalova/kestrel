package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/dmikalova/kestrel/internal/alert"
)

const testUser = "123456789012345678"

// TestMention checks that red and amber alerts mention the user, and that
// green ones do not.
func TestMention(t *testing.T) {
	for _, user := range []string{testUser, ""} {
		var got payload

		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = payload{}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}

			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(srv.Close)

		c, err := New(srv.URL, user)
		if err != nil {
			t.Fatal(err)
		}

		c.http = srv.Client()
		ctx := context.Background()

		for _, tc := range []struct {
			name    string
			send    func() error
			mention bool
		}{
			{"incident open", func() error {
				return c.Incident(ctx, alert.Incident{Policy: "p", Open: true, Summary: "@everyone"})
			}, true},
			{"incident closed", func() error { return c.Incident(ctx, alert.Incident{Policy: "p"}) }, false},
			{"budget warning", func() error { return c.Budget(ctx, alert.Budget{Threshold: 0.5}) }, true},
			{"check down", func() error { return c.Down(ctx, "c", nil, time.Now()) }, true},
			{"check up", func() error { return c.Up(ctx, "c") }, false},
		} {
			if err := tc.send(); err != nil {
				t.Fatal(err)
			}

			var content string

			var users []string

			if tc.mention && user != "" {
				content, users = "<@"+user+">", []string{user}
			}

			if got.Content != content || !slices.Equal(got.AllowedMentions.Users, users) {
				t.Errorf(
					"%s, user %q: content %q, users %v",
					tc.name,
					user,
					got.Content,
					got.AllowedMentions.Users,
				)
			}

			if got.AllowedMentions.Parse == nil || len(got.AllowedMentions.Parse) != 0 {
				t.Errorf("%s: parse %v, want an empty list", tc.name, got.AllowedMentions.Parse)
			}
		}
	}
}

func TestNewRejectsABadUserID(t *testing.T) {
	if _, err := New("https://example.com", "@me"); err == nil {
		t.Error("a user ID that is not a number passed")
	}
}
