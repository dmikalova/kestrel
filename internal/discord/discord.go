// Package discord posts kestrel's alarms to a Discord webhook.
//
// This mirrors den's internal/notify so the two agree on how an alert looks.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dmikalova/kestrel/internal/alert"
)

// Colors for the embed strip. Discord takes a decimal RGB integer.
const (
	colorRed   = 0xCC_33_33
	colorGreen = 0x33_99_55
)

const (
	requestTimeout = 10 * time.Second
	maxAttempts    = 3
)

// Client posts to one webhook URL.
type Client struct {
	webhook string
	userID  string
	http    *http.Client
}

// New returns a client for the given webhook URL. userID is the Discord user
// that each red or amber alert mentions. Empty mentions nobody.
func New(webhook, userID string) (*Client, error) {
	if !strings.HasPrefix(webhook, "https://") {
		return nil, errors.New("the webhook must be an https URL")
	}

	if strings.Trim(userID, "0123456789") != "" {
		return nil, errors.New("the Discord user ID must be a number")
	}

	return &Client{
		webhook: webhook,
		userID:  userID,
		http:    &http.Client{Timeout: requestTimeout},
	}, nil
}

type field struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

type embed struct {
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Color       int     `json:"color"`
	Fields      []field `json:"fields,omitempty"`
	Timestamp   string  `json:"timestamp"`
}

type payload struct {
	// Content holds the mention. Discord does not notify for one in an embed.
	Content string  `json:"content,omitempty"`
	Embeds  []embed `json:"embeds"`
	// Parse stays empty, so text from an alert can never mention anyone.
	AllowedMentions struct {
		Parse []string `json:"parse"`
		Users []string `json:"users,omitempty"`
	} `json:"allowed_mentions"`
}

// Down announces that a check missed its deadline.
func (c *Client) Down(ctx context.Context, name string, last *time.Time, deadline time.Time) error {
	seen := "never"
	if last != nil {
		seen = last.UTC().Format(time.RFC3339)
	}

	return c.send(ctx, embed{
		Title:       fmt.Sprintf("%s is down", name),
		Description: "The check missed its deadline. The job did not report success.",
		Color:       colorRed,
		Fields: []field{
			{Name: "Last ping", Value: seen, Inline: true},
			{Name: "Deadline", Value: deadline.UTC().Format(time.RFC3339), Inline: true},
		},
	})
}

// Up announces that a check that was down has pinged again.
func (c *Client) Up(ctx context.Context, name string) error {
	return c.send(ctx, embed{
		Title:       fmt.Sprintf("%s recovered", name),
		Description: "The check pinged again.",
		Color:       colorGreen,
	})
}

func (c *Client) send(ctx context.Context, e embed) error {
	e.Timestamp = time.Now().UTC().Format(time.RFC3339)

	var p payload
	p.Embeds = []embed{e}
	p.AllowedMentions.Parse = []string{}

	// The channel is muted, so only a mention reaches the reader. A recovery
	// needs no action.
	if c.userID != "" && e.Color != colorGreen {
		p.Content = "<@" + c.userID + ">"
		p.AllowedMentions.Users = []string{c.userID}
	}

	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode the Discord payload: %w", err)
	}

	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			// Linear backoff. Discord's own 429 retry_after is finer grained,
			// but an alarm that is a few seconds late is still an alarm.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt-1) * time.Second):
			}
		}

		retryable, err := c.post(ctx, body)
		if err == nil {
			return nil
		}

		lastErr = err

		if !retryable {
			return err
		}
	}

	return fmt.Errorf("post to Discord after %d attempts: %w", maxAttempts, lastErr)
}

// post reports whether the failure is worth retrying.
func (c *Client) post(ctx context.Context, body []byte) (retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.webhook, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("build the Discord request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return true, fmt.Errorf("send the Discord request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	_, _ = io.Copy(io.Discard, resp.Body)

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return false, nil
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
		return true, fmt.Errorf("discord returned %s", resp.Status)
	default:
		return false, fmt.Errorf("discord returned %s", resp.Status)
	}
}

// colorAmber marks a warning, such as a budget threshold below 100%.
const colorAmber = 0xE0_A0_30

// Budget announces that the spend crossed a budget threshold.
func (c *Client) Budget(ctx context.Context, b alert.Budget) error {
	what := "Spend"
	if b.Forecast {
		what = "Forecast spend"
	}

	color := colorAmber
	if b.Threshold >= 1 && !b.Forecast {
		color = colorRed
	}

	return c.send(ctx, embed{
		Title: fmt.Sprintf("%s passed %.0f%% of the %s budget", what, b.Threshold*100, b.Name),
		Description: fmt.Sprintf(
			"%.2f of %.2f %s spent this month.",
			b.Cost,
			b.Amount,
			b.Currency,
		),
		Color: color,
		Fields: []field{
			{Name: "Period start", Value: b.Period.UTC().Format(time.DateOnly), Inline: true},
		},
	})
}

// Incident announces that a Cloud Monitoring alert opened or closed.
func (c *Client) Incident(ctx context.Context, i alert.Incident) error {
	title, color := i.Policy+" is firing", colorRed
	if !i.Open {
		title, color = i.Policy+" resolved", colorGreen
	}

	e := embed{Title: title, Description: i.Summary, Color: color}
	if i.Condition != "" {
		e.Fields = append(e.Fields, field{Name: "Condition", Value: i.Condition})
	}

	if i.URL != "" {
		e.Fields = append(e.Fields, field{Name: "Incident", Value: i.URL})
	}

	return c.send(ctx, e)
}
