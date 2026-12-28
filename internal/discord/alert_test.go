package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dmikalova/kestrel/internal/alert"
)

// capture returns a client whose webhook records the embeds it receives. The
// webhook must be https, so the test server uses TLS.
func capture(t *testing.T) (*Client, *[]embed) {
	t.Helper()

	var got []embed

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p payload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}

		got = append(got, p.Embeds...)

		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	c, err := New(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}

	c.http = srv.Client()

	return c, &got
}

func TestBudgetEmbed(t *testing.T) {
	c, got := capture(t)
	period := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

	for _, b := range []alert.Budget{
		{Name: "monthly", Threshold: 0.5, Cost: 5, Amount: 10, Currency: "USD", Period: period},
		{Name: "monthly", Threshold: 1, Cost: 10.5, Amount: 10, Currency: "USD", Period: period},
		{Name: "monthly", Threshold: 1, Forecast: true, Cost: 4, Amount: 10, Currency: "USD", Period: period},
	} {
		if err := c.Budget(context.Background(), b); err != nil {
			t.Fatal(err)
		}
	}

	e := *got
	if len(e) != 3 {
		t.Fatalf("embeds = %d", len(e))
	}

	if e[0].Title != "Spend passed 50% of the monthly budget" || e[0].Color != colorAmber ||
		e[0].Description != "5.00 of 10.00 USD spent this month." {
		t.Errorf("50%%: %+v", e[0])
	}

	if e[1].Color != colorRed {
		t.Errorf("100%%: %+v", e[1])
	}

	if !strings.HasPrefix(e[2].Title, "Forecast spend passed 100%") || e[2].Color != colorAmber {
		t.Errorf("forecast: %+v", e[2])
	}
}

func TestIncidentEmbed(t *testing.T) {
	c, got := capture(t)

	if err := c.Incident(context.Background(), alert.Incident{
		Policy: "Rate limit", Condition: "Rate-limited requests", Open: true,
		Summary: "s", URL: "https://example.com/i",
	}); err != nil {
		t.Fatal(err)
	}

	if err := c.Incident(context.Background(), alert.Incident{Policy: "Rate limit"}); err != nil {
		t.Fatal(err)
	}

	e := *got
	if e[0].Title != "Rate limit is firing" || e[0].Color != colorRed || len(e[0].Fields) != 2 {
		t.Errorf("open: %+v", e[0])
	}

	if e[1].Title != "Rate limit resolved" || e[1].Color != colorGreen || len(e[1].Fields) != 0 {
		t.Errorf("closed: %+v", e[1])
	}
}
