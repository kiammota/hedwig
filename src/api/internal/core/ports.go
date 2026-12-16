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
	// AllowFixedWindow uses fixed UTC-aligned windows. A caller can use up to
	// max requests on each side of a boundary (a brief 2x burst).
	AllowFixedWindow(ctx context.Context, key string, now time.Time, window time.Duration, max int) (bool, time.Duration, error)
	ReleaseFixedWindow(ctx context.Context, key string, now time.Time, window time.Duration) error
}

// DeliveryFilter filters and paginates deliveries for administrative inspection.
type DeliveryFilter struct {
	Service  string
	Channel  string
	Status   string
	Query    string
	Page     int
	PageSize int
}

// DeliveryPage holds a paginated slice of delivery records.
type DeliveryPage struct {
	Items      []Delivery
	Total      int64
	Page       int
	PageSize   int
	TotalPages int
}

// DeliverySummary holds aggregate delivery counts and recent failures.
type DeliverySummary struct {
	Total       int64
	ByStatus    map[DeliveryStatus]int64
	RecentFails []Delivery
}

// DeliveryStore persists code delivery records and status updates.
type DeliveryStore interface {
	CreateDelivery(context.Context, Delivery) error
	MarkDeliveryAccepted(ctx context.Context, id, providerMsgID string, now time.Time) error
	MarkDeliveryFailed(ctx context.Context, id string, errorCode *int, now time.Time) error
	GetDelivery(ctx context.Context, service, id string) (Delivery, bool, error)
	GetDeliveryByID(ctx context.Context, id string) (Delivery, bool, error)
	ListDeliveries(ctx context.Context, filter DeliveryFilter) (DeliveryPage, error)
	SummarizeDeliveries(ctx context.Context, recentFailLimit int) (DeliverySummary, error)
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
	Channel() Channel
	Provider() string
	Send(ctx context.Context, req SendRequest) (SendResult, error)
}

// EmailTemplate represents a resolved email template ready to render.
type EmailTemplate interface {
	DeclaredVariables() map[string]struct{}
	Render(data map[string]string) (fromName, subject, text string, err error)
}

// WhatsAppTemplate represents a resolved WhatsApp authentication template.
type WhatsAppTemplate struct {
	Provider              string
	ServiceLabel          string
	TemplateName          string
	Language              string
	CodeExpirationMinutes int // 0 means not declared
	Text                  string
	UsingDefault          bool
}

// TemplateResolver resolves service templates by channel and locale.
type TemplateResolver interface {
	ResolveEmail(service, tmplName, locale string) (EmailTemplate, string, error)
	ResolveWhatsApp(service, tmplName, locale string) (WhatsAppTemplate, string, error)
}

// ServiceTemplateDocument is the editable, persisted template definition for one service.
type ServiceTemplateDocument struct {
	Service          string                             `json:"service" yaml:"service"`
	DisplayName      string                             `json:"display_name,omitempty" yaml:"display_name,omitempty"`
	DefaultLocale    string                             `json:"default_locale" yaml:"default_locale"`
	WhatsAppProvider string                             `json:"whatsapp_provider,omitempty" yaml:"whatsapp_provider,omitempty"`
	Templates        map[string]MessageTemplateDocument `json:"templates" yaml:"templates"`
}

// MessageTemplateDocument defines the email and/or WhatsApp content for one message purpose.
type MessageTemplateDocument struct {
	Variables []string                                  `json:"variables,omitempty" yaml:"variables,omitempty"`
	Email     map[string]EmailTemplateLocaleDocument    `json:"email,omitempty" yaml:"email,omitempty"`
	WhatsApp  map[string]WhatsAppTemplateLocaleDocument `json:"whatsapp,omitempty" yaml:"whatsapp,omitempty"`
}

// EmailTemplateLocaleDocument defines one localized email message.
type EmailTemplateLocaleDocument struct {
	FromName string `json:"from_name" yaml:"from_name"`
	Subject  string `json:"subject" yaml:"subject"`
	Text     string `json:"text" yaml:"text"`
}

// WhatsAppTemplateLocaleDocument defines one localized WhatsApp message.
type WhatsAppTemplateLocaleDocument struct {
	TemplateName          string `json:"template_name,omitempty" yaml:"template_name,omitempty"`
	Language              string `json:"language,omitempty" yaml:"language,omitempty"`
	CodeExpirationMinutes int    `json:"code_expiration_minutes,omitempty" yaml:"code_expiration_minutes,omitempty"`
	Text                  string `json:"text,omitempty" yaml:"text,omitempty"`
}

// ServiceTemplateSummary describes a service's loaded templates without exposing secrets.
type ServiceTemplateSummary struct {
	Service          string            `json:"service"`
	DisplayName      string            `json:"display_name,omitempty"`
	DefaultLocale    string            `json:"default_locale"`
	WhatsAppProvider string            `json:"whatsapp_provider,omitempty"`
	Templates        []TemplateSummary `json:"templates"`
}

// TemplateSummary describes a single template purpose and its configured locales.
type TemplateSummary struct {
	Name      string                  `json:"name"`
	Variables []string                `json:"variables,omitempty"`
	Email     []EmailLocaleSummary    `json:"email,omitempty"`
	WhatsApp  []WhatsAppLocaleSummary `json:"whatsapp,omitempty"`
}

// EmailLocaleSummary describes an email locale entry.
type EmailLocaleSummary struct {
	Locale string `json:"locale"`
}

// WhatsAppLocaleSummary describes a WhatsApp authentication template locale entry.
type WhatsAppLocaleSummary struct {
	Locale                string `json:"locale"`
	TemplateName          string `json:"template_name,omitempty"`
	Language              string `json:"language,omitempty"`
	CodeExpirationMinutes int    `json:"code_expiration_minutes,omitempty"`
	HasText               bool   `json:"has_text,omitempty"`
}

// CatalogInspector provides read-only template inspection and dry-run YAML validation.
type CatalogInspector interface {
	CatalogSummary() []ServiceTemplateSummary
	ValidateYAML(service string, raw []byte) error
}

// TemplateCatalogEditor persists validated template documents and reloads the live resolver.
type TemplateCatalogEditor interface {
	CatalogInspector
	ReadTemplate(service string) (ServiceTemplateDocument, bool, error)
	SaveTemplate(service string, document ServiceTemplateDocument) error
	DeleteTemplate(service string) error
}
