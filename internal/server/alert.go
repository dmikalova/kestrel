package server

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/dmikalova/kestrel/internal/alert"
)

// maxAlertBody bounds a Pub/Sub push body. The GCP alerts are a few KB.
const maxAlertBody = 1 << 20

// alertClaims records which alerts are announced, so each is posted once.
type alertClaims interface {
	ClaimAlert(ctx context.Context, key string) (bool, error)
	ReleaseAlert(ctx context.Context, key string) error
}

// alertPoster announces the GCP alerts.
type alertPoster interface {
	Budget(ctx context.Context, b alert.Budget) error
	Incident(ctx context.Context, i alert.Incident) error
}

// handleAlert announces a GCP alert that Pub/Sub pushed. A 2xx response acks
// the message and any other status makes Pub/Sub retry it, so a message that
// cannot be read is logged and acked: a retry cannot fix it.
func (s *Server) handleAlert(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := s.authorize(r, s.alertAudience, s.alertServiceAccount); err != nil {
		s.log.WarnContext(ctx, "rejected an alert push", "error", err)
		http.Error(w, "forbidden", http.StatusForbidden)

		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxAlertBody))
	if err != nil {
		s.log.ErrorContext(ctx, "read the alert push", "error", err)
		http.Error(w, "bad request", http.StatusBadRequest)

		return
	}

	a, err := alert.Decode(body)
	if err != nil {
		if errors.Is(err, alert.ErrIgnored) {
			s.log.InfoContext(ctx, "an alert needs no announcement")
		} else {
			s.log.ErrorContext(ctx, "decode the alert", "error", err, "body", string(body))
		}

		w.WriteHeader(http.StatusNoContent)

		return
	}

	claimed, err := s.alerts.ClaimAlert(ctx, a.Key)
	if err != nil {
		s.log.ErrorContext(ctx, "claim the alert", "key", a.Key, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	if !claimed {
		s.log.InfoContext(ctx, "the alert is already announced", "key", a.Key)
		w.WriteHeader(http.StatusNoContent)

		return
	}

	postCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()

	if a.Budget != nil {
		err = s.poster.Budget(postCtx, *a.Budget)
	} else {
		err = s.poster.Incident(postCtx, *a.Incident)
	}

	if err != nil {
		// Release the claim so that the retry from Pub/Sub can post it.
		s.log.ErrorContext(ctx, "announce the alert", "key", a.Key, "error", err)

		if err := s.alerts.ReleaseAlert(postCtx, a.Key); err != nil {
			s.log.ErrorContext(ctx, "release the alert", "key", a.Key, "error", err)
		}

		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	s.log.InfoContext(ctx, "announced an alert", "key", a.Key)
	w.WriteHeader(http.StatusNoContent)
}
