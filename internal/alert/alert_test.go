package alert

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func push(t *testing.T, data string, attrs map[string]string) []byte {
	t.Helper()

	var env envelope
	env.Message.Data = base64.StdEncoding.EncodeToString([]byte(data))
	env.Message.Attributes = attrs
	env.Message.MessageID = "1"

	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

var budgetAttrs = map[string]string{"budgetId": "b-1", "billingAccountId": "acct"}

func TestDecodeBudget(t *testing.T) {
	a, err := Decode(push(t, `{
		"budgetDisplayName": "monthly",
		"alertThresholdExceeded": 0.5,
		"costAmount": 5.12,
		"costIntervalStart": "2026-12-01T08:00:00Z",
		"budgetAmount": 10,
		"currencyCode": "USD"
	}`, budgetAttrs))
	if err != nil {
		t.Fatal(err)
	}

	want := Budget{
		Name: "monthly", Threshold: 0.5, Cost: 5.12, Amount: 10, Currency: "USD",
		Period: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC),
	}
	if a.Budget == nil || *a.Budget != want || a.Incident != nil {
		t.Fatalf("Decode = %+v", a)
	}

	if a.Key != "budget:b-1:2026-12-01:actual:0.5" {
		t.Errorf("key = %q", a.Key)
	}
}

func TestDecodeBudgetForecast(t *testing.T) {
	a, err := Decode(push(t, `{
		"budgetDisplayName": "monthly",
		"forecastThresholdExceeded": 1,
		"costAmount": 2,
		"costIntervalStart": "2026-12-01T08:00:00Z",
		"budgetAmount": 10,
		"currencyCode": "USD"
	}`, budgetAttrs))
	if err != nil {
		t.Fatal(err)
	}

	if !a.Budget.Forecast || a.Key != "budget:b-1:2026-12-01:forecast:1" {
		t.Errorf("Decode = %+v %+v", a, a.Budget)
	}
}

func TestDecodeBudgetWithoutThreshold(t *testing.T) {
	_, err := Decode(push(t, `{
		"budgetDisplayName": "monthly",
		"costAmount": 1,
		"costIntervalStart": "2026-12-01T08:00:00Z",
		"budgetAmount": 10
	}`, budgetAttrs))
	if !errors.Is(err, ErrIgnored) {
		t.Errorf("err = %v, want ErrIgnored", err)
	}
}

func TestDecodeIncident(t *testing.T) {
	for _, state := range []string{"open", "closed"} {
		a, err := Decode(push(t, `{"version": "1.2", "incident": {
			"incident_id": "0.abc",
			"policy_name": "Rate limit",
			"condition_name": "Rate-limited requests",
			"state": "`+state+`",
			"summary": "gallery is rate limiting",
			"url": "https://console.cloud.google.com/monitoring/alerting/incidents/0.abc"
		}}`, nil))
		if err != nil {
			t.Fatal(err)
		}

		i := a.Incident
		if i == nil || a.Budget != nil || i.Open != (state == "open") || i.Policy != "Rate limit" ||
			i.Condition != "Rate-limited requests" || i.Summary == "" || i.URL == "" {
			t.Errorf("%s: Decode = %+v", state, i)
		}

		if a.Key != "incident:0.abc:"+state {
			t.Errorf("key = %q", a.Key)
		}
	}
}

func TestDecodeErrors(t *testing.T) {
	for name, body := range map[string][]byte{
		"envelope":        []byte("{"),
		"base64":          []byte(`{"message": {"data": "%%%"}}`),
		"budget json":     push(t, "{", budgetAttrs),
		"budget period":   push(t, `{"alertThresholdExceeded": 1, "costIntervalStart": "x"}`, budgetAttrs),
		"incident json":   push(t, "{", nil),
		"neither":         push(t, `{"hello": "world"}`, nil),
		"incident state":  push(t, `{"incident": {"incident_id": "1", "state": "odd"}}`, nil),
		"incident no id":  push(t, `{"incident": {"state": "open"}}`, nil),
		"empty data body": push(t, "", nil),
	} {
		if _, err := Decode(body); err == nil || errors.Is(err, ErrIgnored) {
			t.Errorf("%s: err = %v, want a decode error", name, err)
		}
	}
}
