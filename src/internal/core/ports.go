package core

import (
	"context"
	"time"
)

// CodeStore persists and validates single-use verification codes.
type CodeStore interface {
	Put(context.Context, Code) error
	PutWithGeneration(context.Context, Code) (string, error)
	Validate(ctx context.Context, service, owner, code string, now time.Time, maxAttempts int) (bool, error)
	Delete(ctx context.Context, service, owner string) (bool, error)
	DeleteGeneration(ctx context.Context, service, owner, generation string) (bool, error)
}

// ServiceStore persists consuming service credentials.
type ServiceStore interface {
	Ping(context.Context) error
	AuthenticateService(ctx context.Context, keyHash string) (string, bool, error)
	CreateService(context.Context, Service) error
	ListServices(context.Context) ([]Service, error)
	RotateServiceKey(ctx context.Context, name, keyHash string, now time.Time) (bool, error)
	RevokeService(ctx context.Context, name string, now time.Time) (bool, error)
}

// RateLimiter enforces send cooldowns and per-recipient hourly limits.
type RateLimiter interface {
	AcquireSendSlot(ctx context.Context, key string, now time.Time, cooldown time.Duration) (bool, time.Duration, error)
	ReleaseSendSlot(ctx context.Context, key string, now time.Time) error
	AllowRecipient(ctx context.Context, key string, now time.Time, window time.Duration, max int) (bool, error)
}

// DeliveryStore persists code delivery records and status updates.
type DeliveryStore interface {
	CreateDelivery(context.Context, Delivery) error
	MarkDeliveryAccepted(ctx context.Context, id, providerMsgID string, now time.Time) error
	MarkDeliveryFailed(ctx context.Context, id string, errorCode *int, now time.Time) error
	GetDelivery(ctx context.Context, service, id string) (Delivery, bool, error)
	UpdateDeliveryStatusByProviderID(ctx context.Context, providerMsgID string, status DeliveryStatus, errorCode *int, now time.Time) (Delivery, bool, error)
	MarkDeliveryReportedByProviderID(ctx context.Context, providerMsgID string, now time.Time) (Delivery, bool, error)
}

// Store combines all storage ports.
type Store interface {
	CodeStore
	ServiceStore
	RateLimiter
	DeliveryStore
}

// SendRequest is a channel-agnostic outbound delivery payload passed to a Sender.
type SendRequest struct {
	To                 string
	Code               string
	FromName           string
	Subject            string
	Text               string
	TemplateName       string
	Language           string
	CodeExpirationMins int
	ScenarioHint       string
}

// SendResult contains provider acceptance metadata.
type SendResult struct {
	ProviderMessageID string
}

// Sender delivers a verification code over a specific channel.
type Sender interface {
	Send(ctx context.Context, req SendRequest) (SendResult, error)
}

// EmailTemplate represents a resolved email template ready to render.
type EmailTemplate interface {
	DeclaredVariables() map[string]struct{}
	Render(data map[string]string) (fromName, subject, text string, err error)
}

// WhatsAppTemplate represents a resolved WhatsApp authentication template.
type WhatsAppTemplate struct {
	TemplateName          string
	Language              string
	CodeExpirationMinutes int // 0 means not declared
}

// TemplateResolver resolves service templates by channel and locale.
type TemplateResolver interface {
	ResolveEmail(service, tmplName, locale string) (EmailTemplate, string, error)
	ResolveWhatsApp(service, tmplName, locale string) (WhatsAppTemplate, string, error)
}
