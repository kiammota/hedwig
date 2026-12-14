package email

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/wneessen/go-mail"

	"codegen/internal/core"
)

const (
	SecurityStartTLS = "starttls"
	SecurityTLS      = "tls"
	SecurityNone     = "none"
)

// Config holds SMTP connection and sender settings.
type Config struct {
	Host        string
	Port        int
	Security    string
	Username    string
	Password    string
	FromAddress string
	Timeout     time.Duration
}

// SMTSender delivers verification emails over SMTP.
type SMTSender struct {
	client      *mail.Client
	fromAddress string
	timeout     time.Duration
}

// NewSMTSender constructs an SMTSender from Config.
func NewSMTSender(cfg *Config) (*SMTSender, error) {
	if cfg == nil {
		return nil, errors.New("smtp config is nil")
	}
	opts := []mail.Option{
		mail.WithPort(cfg.Port),
		mail.WithTimeout(cfg.Timeout),
	}
	switch cfg.Security {
	case SecurityStartTLS:
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
	case SecurityTLS:
		opts = append(opts, mail.WithSSL(), mail.WithTLSPolicy(mail.TLSMandatory))
	case SecurityNone:
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	default:
		return nil, fmt.Errorf("unsupported SMTP security mode %q", cfg.Security)
	}
	if cfg.Username != "" {
		opts = append(opts,
			mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover),
			mail.WithUsername(cfg.Username),
			mail.WithPassword(cfg.Password),
		)
	}

	client, err := mail.NewClient(cfg.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("create SMTP client: %w", err)
	}
	return &SMTSender{
		client:      client,
		fromAddress: cfg.FromAddress,
		timeout:     cfg.Timeout,
	}, nil
}

// Send implements core.Sender for email delivery.
func (s *SMTSender) Channel() core.Channel { return core.ChannelEmail }

func (s *SMTSender) Provider() string { return "smtp" }

func (s *SMTSender) Send(ctx context.Context, req core.SendRequest) (core.SendResult, error) {
	sendCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	msg := mail.NewMsg()
	if req.FromName != "" {
		if err := msg.FromFormat(req.FromName, s.fromAddress); err != nil {
			return core.SendResult{}, fmt.Errorf("set From header: %w", err)
		}
	} else {
		if err := msg.From(s.fromAddress); err != nil {
			return core.SendResult{}, fmt.Errorf("set From header: %w", err)
		}
	}
	if err := msg.To(req.To); err != nil {
		return core.SendResult{}, fmt.Errorf("set To header: %w", err)
	}
	msg.Subject(req.Subject)
	msg.SetGenHeader("Auto-Submitted", "auto-generated")
	msg.SetBodyString(mail.TypeTextPlain, req.Text)

	if err := s.client.DialAndSendWithContext(sendCtx, msg); err != nil {
		return core.SendResult{}, fmt.Errorf("send SMTP message: %w", err)
	}
	return core.SendResult{}, nil
}
