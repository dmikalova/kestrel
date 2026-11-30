package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/idtoken"

	"github.com/dmikalova/kestrel/internal/alert"
)

const (
	pushAccount  = "alerts-push@example.iam.gserviceaccount.com"
	pushAudience = "https://kestrel.example/api/alert"
)

type fakeClaims struct {
	claimed  map[string]bool
	released []string
	err      error
}

func (f *fakeClaims) ClaimAlert(_ context.Context, key string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}

	if f.claimed[key] {
		return false, nil
	}

	f.claimed[key] = true

	return true, nil
}

func (f *fakeClaims) ReleaseAlert(_ context.Context, key string) error {
	delete(f.claimed, key)
	f.released = append(f.released, key)

	return f.err
}

type fakePoster struct {
	budgets   []alert.Budget
	incidents []alert.Incident
	err       error
}

func (f *fakePoster) Budget(_ context.Context, b alert.Budget) error {
	f.budgets = append(f.budgets, b)

	return f.err
}

func (f *fakePoster) Incident(_ context.Context, i alert.Incident) error {
	f.incidents = append(f.incidents, i)

	return f.err
}

func alertServer(claims alertClaims, poster *fakePoster) *Server {
	s := New(Options{
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		AlertAudience:       pushAudience,
		AlertServiceAccount: pushAccount,
	})
	s.alerts = claims
	s.poster = poster
	s.validate = func(_ context.Context, token, audience string) (*idtoken.Payload, error) {
		if token != "good" || audience != pushAudience {
			return nil, errors.New("invalid token")
		}

		return &idtoken.Payload{Claims: map[string]any{
			"email": pushAccount, "email_verified": true,
		}}, nil
	}

	return s
}

func pushBody(t *testing.T, data string, attrs map[string]string) []byte {
	t.Helper()

	b, err := json.Marshal(map[string]any{"message": map[string]any{
		"data":       base64.StdEncoding.EncodeToString([]byte(data)),
		"attributes": attrs,
	}})
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func postAlert(s *Server, token string, body []byte) int {
	r := httptest.NewRequest(http.MethodPost, "/api/alert", bytes.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}

	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)

	return w.Code
}

const budgetJSON = `{"budgetDisplayName": "monthly", "alertThresholdExceeded": 0.5,
	"costAmount": 5, "costIntervalStart": "2026-12-01T08:00:00Z", "budgetAmount": 10,
	"currencyCode": "USD"}`

var budgetAttrs = map[string]string{"budgetId": "b-1"}

func TestAlertPostsABudgetOnce(t *testing.T) {
	claims, poster := &fakeClaims{claimed: map[string]bool{}}, &fakePoster{}
	s := alertServer(claims, poster)
	body := pushBody(t, budgetJSON, budgetAttrs)

	for range 2 {
		if code := postAlert(s, "good", body); code != http.StatusNoContent {
			t.Fatalf("status = %d", code)
		}
	}

	if len(poster.budgets) != 1 || poster.budgets[0].Threshold != 0.5 {
		t.Errorf("budgets = %+v, want one", poster.budgets)
	}
}

func TestAlertPostsIncidentOpenAndClose(t *testing.T) {
	claims, poster := &fakeClaims{claimed: map[string]bool{}}, &fakePoster{}
	s := alertServer(claims, poster)

	for _, state := range []string{"open", "closed"} {
		body := pushBody(t, `{"incident": {"incident_id": "0.a", "policy_name": "Rate limit",
			"state": "`+state+`", "summary": "s"}}`, nil)
		if code := postAlert(s, "good", body); code != http.StatusNoContent {
			t.Fatalf("%s: status = %d", state, code)
		}
	}

	if len(poster.incidents) != 2 || !poster.incidents[0].Open || poster.incidents[1].Open {
		t.Errorf("incidents = %+v", poster.incidents)
	}
}

func TestAlertRejectsOtherCallers(t *testing.T) {
	claims, poster := &fakeClaims{claimed: map[string]bool{}}, &fakePoster{}
	s := alertServer(claims, poster)
	body := pushBody(t, budgetJSON, budgetAttrs)

	for _, token := range []string{"", "bad"} {
		if code := postAlert(s, token, body); code != http.StatusForbidden {
			t.Errorf("token %q: status = %d", token, code)
		}
	}

	// Without a configured service account, the route rejects every caller.
	s.alertServiceAccount = ""
	if code := postAlert(s, "good", body); code != http.StatusForbidden {
		t.Errorf("unconfigured: status = %d", code)
	}

	if len(poster.budgets) != 0 {
		t.Error("a rejected push was posted")
	}
}

func TestAlertAcksWhatItCannotUse(t *testing.T) {
	claims, poster := &fakeClaims{claimed: map[string]bool{}}, &fakePoster{}
	s := alertServer(claims, poster)

	for name, body := range map[string][]byte{
		"malformed":    []byte("{"),
		"no threshold": pushBody(t, `{"costIntervalStart": "2026-12-01T08:00:00Z"}`, budgetAttrs),
	} {
		if code := postAlert(s, "good", body); code != http.StatusNoContent {
			t.Errorf("%s: status = %d, want an ack", name, code)
		}
	}

	if len(poster.budgets)+len(poster.incidents) != 0 {
		t.Error("an unusable message was posted")
	}
}

func TestAlertRetriesWhenThePostFails(t *testing.T) {
	claims := &fakeClaims{claimed: map[string]bool{}}
	poster := &fakePoster{err: errors.New("discord is down")}
	s := alertServer(claims, poster)
	body := pushBody(t, budgetJSON, budgetAttrs)

	if code := postAlert(s, "good", body); code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 so Pub/Sub retries", code)
	}

	if len(claims.released) != 1 || claims.claimed[claims.released[0]] {
		t.Errorf("the claim was not released: %+v", claims)
	}

	// The retry posts it.
	poster.err = nil
	if code := postAlert(
		s,
		"good",
		body,
	); code != http.StatusNoContent ||
		len(poster.budgets) != 2 {
		t.Errorf("retry: status = %d, budgets = %d", code, len(poster.budgets))
	}
}

func TestAlertStoreErrors(t *testing.T) {
	claims := &fakeClaims{claimed: map[string]bool{}, err: errors.New("db down")}
	s := alertServer(claims, &fakePoster{})

	if code := postAlert(
		s,
		"good",
		pushBody(t, budgetJSON, budgetAttrs),
	); code != http.StatusInternalServerError {
		t.Errorf("claim error: status = %d", code)
	}

	// A failed post whose release also fails still asks for a retry.
	claims.err = nil
	poster := &fakePoster{err: errors.New("discord is down")}
	s = alertServer(&releaseFails{fakeClaims: claims}, poster)

	if code := postAlert(
		s,
		"good",
		pushBody(t, budgetJSON, budgetAttrs),
	); code != http.StatusInternalServerError {
		t.Errorf("release error: status = %d", code)
	}
}

type releaseFails struct{ *fakeClaims }

func (releaseFails) ReleaseAlert(context.Context, string) error { return errors.New("db down") }

func TestAlertBodyReadError(t *testing.T) {
	s := alertServer(&fakeClaims{claimed: map[string]bool{}}, &fakePoster{})
	r := httptest.NewRequest(http.MethodPost, "/api/alert", errReader{})
	r.Header.Set("Authorization", "Bearer good")

	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d", w.Code)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
