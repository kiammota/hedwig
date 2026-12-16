package core

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"
)

const (
	MaxEmailTemplateVariables     = 20
	MaxEmailTemplateVariableChars = 256
	MaxWhatsAppCodeLength         = 15
	DeliveryRecordTTL             = 7 * 24 * time.Hour
)

var ReservedEmailTemplateVars = map[string]struct{}{
	"code":               {},
	"expires_in_minutes": {},
	"expires_at":         {},
	"service":            {},
}

type senderKey struct {
	channel  Channel
	provider string
}

// Deliveries orchestrates code generation, rate limiting, storage, and channel delivery.
type Deliveries struct {
	codes      CodeStore
	limiter    RateLimiter
	deliveries DeliveryStore
	templates  TemplateResolver
	email      Sender
	whatsapp   Sender
	senders    map[senderKey]Sender
	limits     Limits
	now        func() time.Time
}

// NewDeliveries constructs a Deliveries use case.
func NewDeliveries(
	codes CodeStore,
	limiter RateLimiter,
	deliveries DeliveryStore,
	templates TemplateResolver,
	email Sender,
	whatsapp Sender,
	limits Limits,
	now func() time.Time,
) *Deliveries {
	if now == nil {
		now = time.Now
	}
	d := &Deliveries{
		codes:      codes,
		limiter:    limiter,
		deliveries: deliveries,
		templates:  templates,
		email:      email,
		whatsapp:   whatsapp,
		senders:    make(map[senderKey]Sender),
		limits:     limits,
		now:        now,
	}
	if email != nil {
		d.RegisterSender(email)
	}
	if whatsapp != nil {
		d.RegisterSender(whatsapp)
	}
	return d
}

// RegisterSender registers a channel/provider sender in the delivery registry.
func (d *Deliveries) RegisterSender(s Sender) {
	if s == nil {
		return
	}
	if d.senders == nil {
		d.senders = make(map[senderKey]Sender)
	}
	d.senders[senderKey{channel: s.Channel(), provider: s.Provider()}] = s
	if s.Channel() == ChannelEmail && d.email == nil {
		d.email = s
	}
	if s.Channel() == ChannelWhatsApp && d.whatsapp == nil {
		d.whatsapp = s
	}
}

// SendEmailInput carries validated-pending input for email delivery.
type SendEmailInput struct {
	Service           string
	Owner             string
	To                string
	Regex             string
	ExpirationSeconds *int
	Template          string
	Locale            string
	Variables         map[string]string
}

// SendEmailOutput describes the outcome of an email send attempt.
type SendEmailOutput struct {
	Service   string
	Owner     string
	Channel   Channel
	Template  string
	Locale    string
	MaskedTo  string
	ExpiresAt time.Time
	Sent      bool
}

// SendWhatsAppInput carries input for WhatsApp OTP delivery.
type SendWhatsAppInput struct {
	Service           string
	Owner             string
	To                string
	Regex             string
	ExpirationSeconds *int
	Template          string
	Locale            string
	ScenarioHint      string
}

// SendWhatsAppOutput describes the outcome of a WhatsApp send attempt.
type SendWhatsAppOutput struct {
	DeliveryID string
	Service    string
	Owner      string
	Channel    Channel
	Provider   string
	Template   string
	Locale     string
	MaskedTo   string
	Status     DeliveryStatus
	ExpiresAt  time.Time
	Sent       bool
}

// SendEmail executes the email delivery flow.
func (d *Deliveries) SendEmail(ctx context.Context, in SendEmailInput) (SendEmailOutput, error) {
	if d.email == nil {
		return SendEmailOutput{}, ErrNotConfigured
	}

	owner, err := ValidateOwner(in.Owner, d.limits.MaxOwnerLength)
	if err != nil {
		return SendEmailOutput{}, err
	}
	expiration, err := ValidateExpiration(in.ExpirationSeconds, d.limits.DefaultExpirationSeconds, d.limits.MaxExpirationSeconds)
	if err != nil {
		return SendEmailOutput{}, err
	}
	to, err := ValidateEmailAddress(in.To)
	if err != nil {
		return SendEmailOutput{}, err
	}
	if !TemplateNamePattern.MatchString(in.Template) {
		return SendEmailOutput{}, &ValidationError{Message: "invalid template name"}
	}
	if in.Locale != "" && !LocaleTagPattern.MatchString(in.Locale) {
		return SendEmailOutput{}, &ValidationError{Message: "invalid locale"}
	}
	if len(in.Variables) > MaxEmailTemplateVariables {
		return SendEmailOutput{}, &ValidationError{Message: fmt.Sprintf("variables must not exceed %d entries", MaxEmailTemplateVariables)}
	}
	for k, v := range in.Variables {
		if _, isReserved := ReservedEmailTemplateVars[k]; isReserved {
			return SendEmailOutput{}, &ValidationError{Message: fmt.Sprintf("variable %q is reserved", k)}
		}
		if HasControlChar(v) || utf8.RuneCountInString(v) > MaxEmailTemplateVariableChars {
			return SendEmailOutput{}, &ValidationError{Message: fmt.Sprintf("variable %q exceeds %d characters or contains control characters", k, MaxEmailTemplateVariableChars)}
		}
	}

	if d.templates == nil {
		return SendEmailOutput{}, ErrTemplateNotFound
	}
	tmpl, chosenLocale, err := d.templates.ResolveEmail(in.Service, in.Template, in.Locale)
	if err != nil {
		return SendEmailOutput{}, err
	}
	declared := tmpl.DeclaredVariables()
	for k := range in.Variables {
		if _, ok := declared[k]; !ok {
			return SendEmailOutput{}, &ValidationError{Message: fmt.Sprintf("undeclared variable %q", k)}
		}
	}
	for k := range declared {
		if _, ok := in.Variables[k]; !ok {
			return SendEmailOutput{}, &ValidationError{Message: fmt.Sprintf("missing required variable %q", k)}
		}
	}

	code, err := GenerateCode(ctx, in.Regex)
	if err != nil {
		return SendEmailOutput{}, fmt.Errorf("code generation failed: %w", err)
	}

	now := d.now().UTC()
	expiresAt := now.Add(time.Duration(expiration) * time.Second)
	expiresInMinutes := (expiration + 59) / 60

	renderData := make(map[string]string, len(in.Variables)+len(ReservedEmailTemplateVars))
	for k, v := range in.Variables {
		renderData[k] = v
	}
	renderData["code"] = code
	renderData["expires_in_minutes"] = strconv.Itoa(expiresInMinutes)
	renderData["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	renderData["service"] = in.Service

	fromName, subject, text, err := tmpl.Render(renderData)
	if err != nil {
		return SendEmailOutput{}, &ValidationError{Message: "template rendering failed"}
	}

	maskedTo := MaskEmail(to)
	cdKey := in.Service + ":" + owner + ":email"
	cooldown := time.Duration(d.limits.SendCooldownSeconds) * time.Second

	out := SendEmailOutput{
		Service:   in.Service,
		Owner:     owner,
		Channel:   ChannelEmail,
		Template:  in.Template,
		Locale:    chosenLocale,
		MaskedTo:  maskedTo,
		ExpiresAt: expiresAt,
	}

	ok, retryAfter, err := d.limiter.AcquireSendSlot(ctx, cdKey, now, cooldown)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if !ok {
		return out, &RateLimitedError{RetryAfter: retryAfter, Message: "send cooldown active"}
	}

	rcKey := fmt.Sprintf("%s:%s", in.Service, HashRecipient(in.Service, strings.ToLower(to)))
	allowed, err := d.limiter.AllowRecipient(ctx, rcKey, now, time.Hour, d.limits.SendMaxPerRecipientPerHour)
	if err != nil {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if !allowed {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		nextHour := now.Truncate(time.Hour).Add(time.Hour)
		return out, &RateLimitedError{RetryAfter: nextHour.Sub(now), Message: "recipient hourly limit exceeded"}
	}

	gen, err := d.codes.PutWithGeneration(ctx, Code{
		Service:   in.Service,
		Owner:     owner,
		Code:      code,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}

	_, err = d.email.Send(ctx, SendRequest{
		To:       to,
		Code:     code,
		FromName: fromName,
		Subject:  subject,
		Text:     text,
	})
	if err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = d.codes.DeleteGeneration(rollbackCtx, in.Service, owner, gen)
		_ = d.limiter.ReleaseSendSlot(rollbackCtx, cdKey, now)
		return out, err
	}

	out.Sent = true
	return out, nil
}

// SendWhatsApp executes the WhatsApp verification code delivery flow.
func (d *Deliveries) SendWhatsApp(ctx context.Context, in SendWhatsAppInput) (SendWhatsAppOutput, error) {
	hasAnyWhatsApp := false
	for k := range d.senders {
		if k.channel == ChannelWhatsApp {
			hasAnyWhatsApp = true
			break
		}
	}
	if !hasAnyWhatsApp {
		return SendWhatsAppOutput{}, ErrNotConfigured
	}

	owner, err := ValidateOwner(in.Owner, d.limits.MaxOwnerLength)
	if err != nil {
		return SendWhatsAppOutput{}, err
	}
	to, err := ValidateE164Phone(in.To)
	if err != nil {
		return SendWhatsAppOutput{}, err
	}
	templateName := strings.TrimSpace(in.Template)
	if templateName == "" {
		templateName = "default"
	}
	if !TemplateNamePattern.MatchString(templateName) {
		return SendWhatsAppOutput{}, &ValidationError{Message: "invalid template name"}
	}
	if in.Locale != "" && !LocaleTagPattern.MatchString(in.Locale) {
		return SendWhatsAppOutput{}, &ValidationError{Message: "invalid locale"}
	}

	if d.templates == nil {
		return SendWhatsAppOutput{}, ErrTemplateNotFound
	}
	tmpl, chosenLocale, err := d.templates.ResolveWhatsApp(in.Service, templateName, in.Locale)
	if err != nil {
		return SendWhatsAppOutput{}, err
	}

	provider := tmpl.Provider
	if provider == "" {
		if _, ok := d.senders[senderKey{channel: ChannelWhatsApp, provider: "meta"}]; ok {
			provider = "meta"
		} else {
			for k := range d.senders {
				if k.channel == ChannelWhatsApp {
					provider = k.provider
					break
				}
			}
		}
	}
	sender, ok := d.senders[senderKey{channel: ChannelWhatsApp, provider: provider}]
	if !ok {
		return SendWhatsAppOutput{}, ErrNotConfigured
	}
	if hc, ok := sender.(interface{ ConnectionDown() bool }); ok && hc.ConnectionDown() {
		return SendWhatsAppOutput{Provider: provider}, &ServiceBusyError{
			RetryAfter: 10 * time.Second,
			Message:    "whatsapp connection is down",
		}
	}

	// Expiration alignment: meta honors code_expiration_minutes; evolution uses standard expiration.
	var expiration int
	if provider != "evolution" && tmpl.CodeExpirationMinutes > 0 {
		templateMax := tmpl.CodeExpirationMinutes * 60
		if in.ExpirationSeconds == nil {
			expiration = templateMax
			if expiration > d.limits.MaxExpirationSeconds {
				expiration = d.limits.MaxExpirationSeconds
			}
		} else {
			expiration, err = ValidateExpiration(in.ExpirationSeconds, d.limits.DefaultExpirationSeconds, d.limits.MaxExpirationSeconds)
			if err != nil {
				return SendWhatsAppOutput{}, err
			}
			if expiration > templateMax {
				return SendWhatsAppOutput{}, &ValidationError{
					Message: fmt.Sprintf("expiration_seconds must not exceed template code_expiration_minutes (%d seconds)", templateMax),
				}
			}
		}
	} else {
		expiration, err = ValidateExpiration(in.ExpirationSeconds, d.limits.DefaultExpirationSeconds, d.limits.MaxExpirationSeconds)
		if err != nil {
			return SendWhatsAppOutput{}, err
		}
	}

	code, err := GenerateCodeWithMaxCharacters(ctx, in.Regex, MaxWhatsAppCodeLength)
	if err != nil {
		return SendWhatsAppOutput{}, fmt.Errorf("code generation failed: %w", err)
	}

	now := d.now().UTC()
	expiresAt := now.Add(time.Duration(expiration) * time.Second)

	var renderedText string
	if provider == "evolution" {
		if strings.TrimSpace(tmpl.Text) == "" {
			return SendWhatsAppOutput{}, ErrTemplateNotFound
		}
		expiresInMinutes := (expiration + 59) / 60
		label := tmpl.ServiceLabel
		if label == "" {
			label = TitleCaseSlug(in.Service)
		}
		renderedText, err = RenderWhatsAppText(tmpl.Text, map[string]string{
			"code":               code,
			"expires_in_minutes": strconv.Itoa(expiresInMinutes),
			"expires_in_text":    FormatExpiresInText(expiresInMinutes, chosenLocale),
			"expires_at":         expiresAt.UTC().Format(time.RFC3339),
			"service":            in.Service,
			"service_label":      label,
		})
		if err != nil {
			return SendWhatsAppOutput{}, &ValidationError{Message: "template rendering failed"}
		}
	}

	maskedTo := MaskPhone(to)
	rcHash := HashRecipient(in.Service, to)

	out := SendWhatsAppOutput{
		Service:   in.Service,
		Owner:     owner,
		Channel:   ChannelWhatsApp,
		Provider:  provider,
		Template:  templateName,
		Locale:    chosenLocale,
		MaskedTo:  maskedTo,
		ExpiresAt: expiresAt,
	}

	cdKey := in.Service + ":" + owner + ":whatsapp"
	cooldown := time.Duration(d.limits.SendCooldownSeconds) * time.Second

	acquired, retryAfter, err := d.limiter.AcquireSendSlot(ctx, cdKey, now, cooldown)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if !acquired {
		return out, &RateLimitedError{RetryAfter: retryAfter, Message: "send cooldown active"}
	}

	rcKey := fmt.Sprintf("%s:%s", in.Service, rcHash)
	allowed, err := d.limiter.AllowRecipient(ctx, rcKey, now, time.Hour, d.limits.SendMaxPerRecipientPerHour)
	if err != nil {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if !allowed {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		nextHour := now.Truncate(time.Hour).Add(time.Hour)
		return out, &RateLimitedError{RetryAfter: nextHour.Sub(now), Message: "recipient hourly limit exceeded"}
	}

	if provider == "evolution" && d.limits.EvolutionMaxPerMinute > 0 {
		evoAllowed, evoRetryAfter, err := d.limiter.AllowFixedWindow(ctx, "evo:global", now, time.Minute, d.limits.EvolutionMaxPerMinute)
		if err != nil {
			_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
			return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
		}
		if !evoAllowed {
			_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
			return out, &ServiceBusyError{RetryAfter: evoRetryAfter, Message: "evolution global rate limit exceeded"}
		}
	}

	deliveryID, err := GenerateDeliveryID()
	if err != nil {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		return out, fmt.Errorf("delivery id generation failed: %w", err)
	}
	out.DeliveryID = deliveryID

	gen, err := d.codes.PutWithGeneration(ctx, Code{
		Service:   in.Service,
		Owner:     owner,
		Code:      code,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		_ = d.limiter.ReleaseSendSlot(ctx, cdKey, now)
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}

	delivery := Delivery{
		ID:              deliveryID,
		Service:         in.Service,
		Owner:           owner,
		Channel:         ChannelWhatsApp,
		Provider:        provider,
		Template:        templateName,
		Locale:          chosenLocale,
		Generation:      gen,
		Status:          StatusPending,
		RecipientHash:   rcHash,
		RecipientMasked: maskedTo,
		CreatedAt:       now,
		UpdatedAt:       now,
		ExpiresAt:       now.Add(DeliveryRecordTTL),
	}
	if err := d.deliveries.CreateDelivery(ctx, delivery); err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = d.codes.DeleteGeneration(rollbackCtx, in.Service, owner, gen)
		_ = d.limiter.ReleaseSendSlot(rollbackCtx, cdKey, now)
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}

	res, err := sender.Send(ctx, SendRequest{
		To:                 to,
		Code:               code,
		Text:               renderedText,
		TemplateName:       tmpl.TemplateName,
		Language:           tmpl.Language,
		CodeExpirationMins: tmpl.CodeExpirationMinutes,
		ScenarioHint:       in.ScenarioHint,
	})
	if err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = d.codes.DeleteGeneration(rollbackCtx, in.Service, owner, gen)
		_ = d.limiter.ReleaseSendSlot(rollbackCtx, cdKey, now)
		var errCodePtr *int
		var dErr *DeliveryError
		if errors.As(err, &dErr) && dErr.ProviderCode != 0 {
			c := dErr.ProviderCode
			errCodePtr = &c
		}
		_ = d.deliveries.MarkDeliveryFailed(rollbackCtx, deliveryID, errCodePtr, d.now().UTC())
		return out, err
	}

	if err := d.deliveries.MarkDeliveryAccepted(ctx, deliveryID, res.ProviderMessageID, d.now().UTC()); err != nil {
		return out, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}

	out.Sent = true
	out.Status = StatusAccepted
	return out, nil
}

// RenderWhatsAppText renders a validated WhatsApp text template with missingkey=error.
func RenderWhatsAppText(raw string, data map[string]string) (string, error) {
	t, err := template.New("wa").Option("missingkey=error").Parse(raw)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// GetDelivery fetches a delivery record scoped to service.
func (d *Deliveries) GetDelivery(ctx context.Context, service, id string) (Delivery, error) {
	if !DeliveryIDPattern.MatchString(id) {
		return Delivery{}, &ValidationError{Message: "invalid delivery_id"}
	}
	item, found, err := d.deliveries.GetDelivery(ctx, service, id)
	if err != nil {
		return Delivery{}, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if !found {
		return Delivery{}, ErrDeliveryNotFound
	}
	return item, nil
}

const webhookDeliveryLookupRetries = 2

func waitForWebhookDelivery(ctx context.Context, attempt int) error {
	delay := time.Duration(attempt+1) * 20 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ApplyStatusUpdate applies a webhook status update idempotently and invalidates codes on failure.
// A provider can emit its webhook before Send returns and stores the provider message ID;
// retry an unmatched lookup briefly to avoid losing that event in the race.
func (d *Deliveries) ApplyStatusUpdate(ctx context.Context, providerMsgID string, status DeliveryStatus, errorCode *int) (Delivery, bool, error) {
	if providerMsgID == "" {
		return Delivery{}, false, nil
	}
	var deliv Delivery
	var updated bool
	var err error
	for attempt := 0; attempt <= webhookDeliveryLookupRetries; attempt++ {
		deliv, updated, err = d.deliveries.UpdateDeliveryStatusByProviderID(ctx, providerMsgID, status, errorCode, d.now().UTC())
		if err != nil || updated || deliv.ID != "" || attempt == webhookDeliveryLookupRetries {
			break
		}
		if err := waitForWebhookDelivery(ctx, attempt); err != nil {
			return Delivery{}, false, err
		}
	}
	if err != nil {
		return Delivery{}, false, err
	}
	if updated && status == StatusFailed && deliv.Generation != "" {
		_, _ = d.codes.DeleteGeneration(ctx, deliv.Service, deliv.Owner, deliv.Generation)
	}
	return deliv, updated, nil
}

// ReportButton handles DID_NOT_REQUEST_CODE button webhooks.
func (d *Deliveries) ReportButton(ctx context.Context, contextMsgID string) (Delivery, bool, error) {
	if contextMsgID == "" {
		return Delivery{}, false, nil
	}
	var deliv Delivery
	var updated bool
	var err error
	for attempt := 0; attempt <= webhookDeliveryLookupRetries; attempt++ {
		deliv, updated, err = d.deliveries.MarkDeliveryReportedByProviderID(ctx, contextMsgID, d.now().UTC())
		if err != nil || updated || deliv.ID != "" || attempt == webhookDeliveryLookupRetries {
			break
		}
		if err := waitForWebhookDelivery(ctx, attempt); err != nil {
			return Delivery{}, false, err
		}
	}
	if err != nil {
		return Delivery{}, false, err
	}
	if updated && deliv.Generation != "" {
		_, _ = d.codes.DeleteGeneration(ctx, deliv.Service, deliv.Owner, deliv.Generation)
	}
	return deliv, updated, nil
}

// GetDeliveryAdmin fetches a delivery record across all services for the admin console.
func (d *Deliveries) GetDeliveryAdmin(ctx context.Context, id string) (Delivery, error) {
	if !DeliveryIDPattern.MatchString(id) {
		return Delivery{}, &ValidationError{Message: "invalid delivery_id"}
	}
	item, found, err := d.deliveries.GetDeliveryByID(ctx, id)
	if err != nil {
		return Delivery{}, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if !found {
		return Delivery{}, ErrDeliveryNotFound
	}
	return item, nil
}

// ListDeliveries returns a paginated, filtered list of deliveries for the admin console.
func (d *Deliveries) ListDeliveries(ctx context.Context, filter DeliveryFilter) (DeliveryPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}
	page, err := d.deliveries.ListDeliveries(ctx, filter)
	if err != nil {
		return DeliveryPage{}, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return page, nil
}

// SummarizeDeliveries returns aggregate delivery counts and recent failures.
func (d *Deliveries) SummarizeDeliveries(ctx context.Context, recentFailLimit int) (DeliverySummary, error) {
	if recentFailLimit < 1 {
		recentFailLimit = 10
	}
	if recentFailLimit > 50 {
		recentFailLimit = 50
	}
	sum, err := d.deliveries.SummarizeDeliveries(ctx, recentFailLimit)
	if err != nil {
		return DeliverySummary{}, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return sum, nil
}
