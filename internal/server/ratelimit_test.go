package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestLimit checks that one IP gets 429 after the burst, and that the exempt
// paths and other IPs still get through.
func TestLimit(t *testing.T) {
	h := limit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	send := func(path, ip string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Forwarded-For", ip)

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		return w.Code
	}

	for range limits.Burst {
		send("/", "203.0.113.1")
	}

	if got := send("/", "203.0.113.1"); got != http.StatusTooManyRequests {
		t.Errorf("over the burst: %d, want 429", got)
	}

	for _, p := range limits.Exempt {
		if got := send(p, "203.0.113.1"); got != http.StatusOK {
			t.Errorf("exempt %s: %d", p, got)
		}
	}

	if got := send("/", "203.0.113.2"); got != http.StatusOK {
		t.Errorf("another IP: %d", got)
	}
}
