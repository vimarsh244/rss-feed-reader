// Package mailer sends email through SMTP.
package mailer

import (
	"context"
	"errors"
	"time"

	mail "github.com/wneessen/go-mail"

	"github.com/vimarsh244/rss-feed-reader/internal/settings"
)

type Message struct {
	To      string
	Subject string
	HTML    string
	Text    string
}

// Send delivers msg using the SMTP configuration currently in effect.
func Send(ctx context.Context, cfg settings.SMTP, msg Message) error {
	if !cfg.Configured() {
		return errors.New("SMTP is not configured (set SMTP_HOST and SMTP_FROM, or configure it in the admin panel)")
	}
	m := mail.NewMsg()
	if err := m.From(cfg.From); err != nil {
		return err
	}
	if err := m.To(msg.To); err != nil {
		return err
	}
	m.Subject(msg.Subject)
	m.SetDate()
	m.SetMessageID()
	m.SetBodyString(mail.TypeTextPlain, msg.Text)
	m.AddAlternativeString(mail.TypeTextHTML, msg.HTML)

	opts := []mail.Option{mail.WithPort(cfg.Port), mail.WithTimeout(30 * time.Second)}
	switch cfg.TLS {
	case "tls", "ssl":
		opts = append(opts, mail.WithSSL())
	case "none", "off", "plain":
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	default:
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
	}
	if cfg.Username != "" {
		opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover), mail.WithUsername(cfg.Username), mail.WithPassword(cfg.Password))
	}
	c, err := mail.NewClient(cfg.Host, opts...)
	if err != nil {
		return err
	}
	return c.DialAndSendWithContext(ctx, m)
}
