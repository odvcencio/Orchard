package email

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/resend/resend-go/v2"
)

// Service sends transactional emails via Resend.
type Service struct {
	client *resend.Client
	from   string
}

// New creates an email service. If apiKey is empty, sends are logged but not delivered.
func New(apiKey, fromAddress string) *Service {
	if fromAddress == "" {
		fromAddress = "Orchard <noreply@orchard.m31labs.dev>"
	}
	var client *resend.Client
	if apiKey != "" {
		client = resend.NewClient(apiKey)
	}
	return &Service{client: client, from: fromAddress}
}

// Enabled returns true if the service has a configured Resend client.
func (s *Service) Enabled() bool {
	return s.client != nil
}

// Send dispatches an email. If the service is not enabled, it logs the send and returns nil.
func (s *Service) Send(ctx context.Context, to, subject, html, text string) error {
	if s.client == nil {
		slog.Info("email send (dry run)", "to", to, "subject", subject)
		return nil
	}

	params := &resend.SendEmailRequest{
		From:    s.from,
		To:      []string{to},
		Subject: subject,
		Html:    html,
		Text:    text,
		Headers: map[string]string{
			"List-Unsubscribe": "<mailto:unsubscribe@orchard.m31labs.dev>",
		},
	}

	sent, err := s.client.Emails.SendWithContext(ctx, params)
	if err != nil {
		return fmt.Errorf("resend send: %w", err)
	}
	slog.Info("email sent", "to", to, "subject", subject, "id", sent.Id)
	return nil
}
