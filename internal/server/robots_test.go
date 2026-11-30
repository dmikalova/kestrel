package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestRobots(t *testing.T) {
	want, err := os.ReadFile("robots.txt")
	if err != nil {
		t.Fatal(err)
	}

	h := New(Options{}).Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))

	if rec.Code != http.StatusOK {
		t.Errorf("GET /robots.txt = %d, want 200", rec.Code)
	}

	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}

	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Errorf("body = %q, want robots.txt", rec.Body.String())
	}
}
