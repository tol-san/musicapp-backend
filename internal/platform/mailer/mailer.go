package mailer

import (
	"context"
	"log/slog"
)

type Body struct {
	Text string
	HTML string
}

type Mailer interface {
	Send(ctx context.Context, to, subject string, body Body) error
}

// LogMailer prints emails to the log. Dev only.
type LogMailer struct{}

func (LogMailer) Send(_ context.Context, to, subject string, body Body) error {
	slog.Info("EMAIL", "to", to, "subject", subject, "body", body.Text)
	return nil
}
