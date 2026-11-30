// Package alert decodes the GCP alerts that Pub/Sub pushes to kestrel.
//
// One topic carries two kinds of message: Cloud Billing budget notifications
// and Cloud Monitoring incidents. Each decoded alert has a key. kestrel posts
// an alert to Discord only the first time it sees the key, so a budget that
// publishes the same threshold every half hour is announced once.
package alert

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// ErrIgnored means the message is valid but needs no announcement, such as a
// budget update that crossed no threshold.
var ErrIgnored = errors.New("the message needs no announcement")

// Budget is a budget threshold that the spend crossed.
type Budget struct {
	Name string
	// Forecast is true when the forecast spend, not the actual spend, crossed
	// the threshold.
	Forecast  bool
	Threshold float64
	Cost      float64
	Amount    float64
	Currency  string
	Period    time.Time
}

// Incident is a Cloud Monitoring incident that opened or closed.
type Incident struct {
	ID        string
	Policy    string
	Condition string
	// Open is false when the incident closed.
	Open    bool
	Summary string
	URL     string
}

// Alert is one decoded message. Exactly one of Budget and Incident is set.
type Alert struct {
	// Key identifies the event. A repeat of the event has the same key.
	Key      string
	Budget   *Budget
	Incident *Incident
}

// envelope is the body of a Pub/Sub push request.
type envelope struct {
	Message struct {
		Data       string            `json:"data"`
		Attributes map[string]string `json:"attributes"`
		MessageID  string            `json:"messageId"`
	} `json:"message"`
}

// budgetData is the JSON that Cloud Billing publishes (schema version 1.0).
type budgetData struct {
	BudgetDisplayName         string   `json:"budgetDisplayName"`
	AlertThresholdExceeded    *float64 `json:"alertThresholdExceeded"`
	ForecastThresholdExceeded *float64 `json:"forecastThresholdExceeded"`
	CostAmount                float64  `json:"costAmount"`
	CostIntervalStart         string   `json:"costIntervalStart"`
	BudgetAmount              float64  `json:"budgetAmount"`
	CurrencyCode              string   `json:"currencyCode"`
}

// incidentData is the JSON that a Cloud Monitoring Pub/Sub channel publishes.
type incidentData struct {
	Incident *struct {
		IncidentID    string `json:"incident_id"`
		PolicyName    string `json:"policy_name"`
		ConditionName string `json:"condition_name"`
		State         string `json:"state"`
		Summary       string `json:"summary"`
		URL           string `json:"url"`
	} `json:"incident"`
}

// Decode reads a Pub/Sub push body. It returns ErrIgnored for a message that
// needs no announcement, and another error for a message it cannot read.
func Decode(body []byte) (Alert, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return Alert{}, fmt.Errorf("decode the push envelope: %w", err)
	}

	data, err := base64.StdEncoding.DecodeString(env.Message.Data)
	if err != nil {
		return Alert{}, fmt.Errorf("decode the message data: %w", err)
	}

	// Cloud Billing sets these attributes. Cloud Monitoring sets none.
	if id := env.Message.Attributes["budgetId"]; id != "" {
		return decodeBudget(id, data)
	}

	return decodeIncident(data)
}

func decodeBudget(id string, data []byte) (Alert, error) {
	var b budgetData
	if err := json.Unmarshal(data, &b); err != nil {
		return Alert{}, fmt.Errorf("decode the budget notification: %w", err)
	}

	period, err := time.Parse(time.RFC3339, b.CostIntervalStart)
	if err != nil {
		return Alert{}, fmt.Errorf("decode the budget period: %w", err)
	}

	budget := Budget{
		Name:     b.BudgetDisplayName,
		Cost:     b.CostAmount,
		Amount:   b.BudgetAmount,
		Currency: b.CurrencyCode,
		Period:   period,
	}

	// The actual spend is the stronger signal, so it wins when both are set.
	switch {
	case b.AlertThresholdExceeded != nil:
		budget.Threshold = *b.AlertThresholdExceeded
	case b.ForecastThresholdExceeded != nil:
		budget.Threshold = *b.ForecastThresholdExceeded
		budget.Forecast = true
	default:
		return Alert{}, ErrIgnored
	}

	kind := "actual"
	if budget.Forecast {
		kind = "forecast"
	}

	key := fmt.Sprintf(
		"budget:%s:%s:%s:%s",
		id,
		period.UTC().Format(time.DateOnly),
		kind,
		strconv.FormatFloat(budget.Threshold, 'f', -1, 64),
	)

	return Alert{Key: key, Budget: &budget}, nil
}

func decodeIncident(data []byte) (Alert, error) {
	var d incidentData
	if err := json.Unmarshal(data, &d); err != nil {
		return Alert{}, fmt.Errorf("decode the incident: %w", err)
	}

	if d.Incident == nil || d.Incident.IncidentID == "" {
		return Alert{}, errors.New("the message is neither a budget nor an incident")
	}

	i := d.Incident

	var open bool

	switch i.State {
	case "open":
		open = true
	case "closed":
		open = false
	default:
		return Alert{}, fmt.Errorf("the incident has an unknown state %q", i.State)
	}

	return Alert{
		Key: "incident:" + i.IncidentID + ":" + i.State,
		Incident: &Incident{
			ID:        i.IncidentID,
			Policy:    i.PolicyName,
			Condition: i.ConditionName,
			Open:      open,
			Summary:   i.Summary,
			URL:       i.URL,
		},
	}, nil
}
