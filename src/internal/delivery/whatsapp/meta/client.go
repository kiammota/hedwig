package meta

// Verified against Meta WhatsApp Business Platform Cloud API v27.0 (December 2026):
// - Authentication templates (copy-code): https://developers.facebook.com/documentation/business-messaging/whatsapp/templates/authentication-templates/copy-code-button-authentication-templates
// - Time-to-live (message_send_ttl_seconds): https://developers.facebook.com/documentation/business-messaging/whatsapp/templates/time-to-live
// - Message Templates API: https://developers.facebook.com/documentation/business-messaging/whatsapp/reference/whatsapp-business-account/message-template-api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"codegen/internal/core"
)

const maxGraphResponseBytes = 1 << 20 // 1 MiB

// Config holds Meta WhatsApp Business Platform Cloud API configuration.
type Config struct {
	AccessToken   string
	PhoneNumberID string
	AppSecret     string
	VerifyToken   string
	WABAID        string
	APIVersion    string
	APIBaseURL    string
	Timeout       time.Duration
}

// SendingEnabled reports whether outbound WhatsApp sending is configured.
func (c *Config) SendingEnabled() bool {
	return c != nil && c.AccessToken != "" && c.PhoneNumberID != ""
}

// WebhooksEnabled reports whether webhook verification and signature checks are configured.
func (c *Config) WebhooksEnabled() bool {
	return c != nil && c.AppSecret != "" && c.VerifyToken != ""
}

// Sender implements core.Sender for Meta WhatsApp Business Platform Cloud API.
type Sender struct {
	client        *http.Client
	accessToken   string
	phoneNumberID string
	apiVersion    string
	apiBaseURL    string
	timeout       time.Duration
}

// NewSender constructs a WhatsApp Sender with hardened HTTP transport settings.
func NewSender(cfg *Config) (*Sender, error) {
	if cfg == nil || !cfg.SendingEnabled() {
		return nil, errors.New("whatsapp sending configuration is incomplete")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if timeout > 8*time.Second {
		timeout = 8 * time.Second
	}

	dialer := &net.Dialer{
		Timeout: timeout,
	}
	tr := &http.Transport{
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: timeout,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	return &Sender{
		client:        client,
		accessToken:   cfg.AccessToken,
		phoneNumberID: cfg.PhoneNumberID,
		apiVersion:    cfg.APIVersion,
		apiBaseURL:    strings.TrimRight(cfg.APIBaseURL, "/"),
		timeout:       timeout,
	}, nil
}

type sendPayload struct {
	MessagingProduct string          `json:"messaging_product"`
	RecipientType    string          `json:"recipient_type"`
	To               string          `json:"to"`
	Type             string          `json:"type"`
	Template         templatePayload `json:"template"`
}

type templatePayload struct {
	Name       string             `json:"name"`
	Language   languagePayload    `json:"language"`
	Components []componentPayload `json:"components"`
}

type languagePayload struct {
	Code string `json:"code"`
}

type componentPayload struct {
	Type       string             `json:"type"`
	SubType    string             `json:"sub_type,omitempty"`
	Index      string             `json:"index,omitempty"`
	Parameters []parameterPayload `json:"parameters"`
}

type parameterPayload struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type sendResponse struct {
	Messages []struct {
		ID string `json:"id"`
	} `json:"messages"`
}

// Send dispatches an authentication copy-code template via the Graph API.
func (s *Sender) Channel() core.Channel { return core.ChannelWhatsApp }

func (s *Sender) Provider() string { return "meta" }

func (s *Sender) Send(ctx context.Context, req core.SendRequest) (core.SendResult, error) {
	sendCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	recipient := strings.TrimPrefix(req.To, "+")
	payload := sendPayload{
		MessagingProduct: "whatsapp",
		RecipientType:    "individual",
		To:               recipient,
		Type:             "template",
		Template: templatePayload{
			Name:     req.TemplateName,
			Language: languagePayload{Code: req.Language},
			Components: []componentPayload{
				{
					Type:       "body",
					Parameters: []parameterPayload{{Type: "text", Text: req.Code}},
				},
				{
					Type:       "button",
					SubType:    "url",
					Index:      "0",
					Parameters: []parameterPayload{{Type: "text", Text: req.Code}},
				},
			},
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return core.SendResult{}, &core.DeliveryError{
			Kind:   core.ErrorKindRejected,
			Detail: "failed to encode request payload",
		}
	}

	endpoint := fmt.Sprintf("%s/%s/%s/messages", s.apiBaseURL, url.PathEscape(s.apiVersion), url.PathEscape(s.phoneNumberID))
	httpReq, err := http.NewRequestWithContext(sendCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return core.SendResult{}, &core.DeliveryError{
			Kind:   core.ErrorKindConfig,
			Detail: "invalid Graph API endpoint configuration",
		}
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.accessToken)
	httpReq.Header.Set("Content-Type", "application/json")
	if req.ScenarioHint != "" {
		httpReq.Header.Set("X-Hedwig-Fake-Scenario", req.ScenarioHint)
	}

	resp, err := s.client.Do(httpReq)
	if err != nil {
		// Never expose request URL, headers, or token in returned error.
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "Graph API request failed or timed out",
		}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxGraphResponseBytes))
	if err != nil {
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "failed to read Graph API response",
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return core.SendResult{}, ClassifyGraphError(resp.StatusCode, resp.Header.Get("Retry-After"), respBody)
	}

	var parsed sendResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "malformed Graph API success response",
		}
	}
	if len(parsed.Messages) == 0 || strings.TrimSpace(parsed.Messages[0].ID) == "" {
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "Graph API response missing message id",
		}
	}

	return core.SendResult{ProviderMessageID: parsed.Messages[0].ID}, nil
}

// OnlineTemplateCheckResult describes a verified template from Meta's Message Template API.
type OnlineTemplateCheckResult struct {
	Service               string
	Template              string
	Locale                string
	TemplateName          string
	Language              string
	Status                string
	Category              string
	TTLSeconds            *int
	CodeExpirationMinutes *int
	Warnings              []string
}

type graphTemplateListResponse struct {
	Data []graphTemplate `json:"data"`
}

type graphTemplate struct {
	Name                  string                   `json:"name"`
	Language              string                   `json:"language"`
	Status                string                   `json:"status"`
	Category              string                   `json:"category"`
	MessageSendTTLSeconds *int                     `json:"message_send_ttl_seconds"`
	Components            []graphTemplateComponent `json:"components"`
}

type graphTemplateComponent struct {
	Type                  string                `json:"type"`
	CodeExpirationMinutes *int                  `json:"code_expiration_minutes"`
	Buttons               []graphTemplateButton `json:"buttons"`
}

type graphTemplateButton struct {
	Type    string `json:"type"`
	OTPType string `json:"otp_type"`
}

// TemplateRef is the subset of template metadata needed for online verification.
type TemplateRef struct {
	Service               string
	Template              string
	Locale                string
	TemplateName          string
	Language              string
	CodeExpirationMinutes int
}

// VerifyTemplatesOnline queries GET /<WABA_ID>/message_templates and verifies every referenced template.
func VerifyTemplatesOnline(ctx context.Context, cfg *Config, refs []TemplateRef) ([]OnlineTemplateCheckResult, error) {
	if cfg == nil || cfg.AccessToken == "" || cfg.WABAID == "" {
		return nil, errors.New("HEDWIG_WHATSAPP_ACCESS_TOKEN and HEDWIG_WHATSAPP_WABA_ID are required for --online")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: timeout}).DialContext,
			TLSHandshakeTimeout: timeout,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	base := strings.TrimRight(cfg.APIBaseURL, "/")
	results := make([]OnlineTemplateCheckResult, 0, len(refs))
	var errs []string

	for _, ref := range refs {
		u := fmt.Sprintf("%s/%s/%s/message_templates?name=%s&fields=name,language,status,category,components,message_send_ttl_seconds",
			base, url.PathEscape(cfg.APIVersion), url.PathEscape(cfg.WABAID), url.QueryEscape(ref.TemplateName))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): invalid URL", ref.Service, ref.Template, ref.Locale))
			continue
		}
		req.Header.Set("Authorization", "Bearer "+cfg.AccessToken)

		resp, err := client.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): request failed", ref.Service, ref.Template, ref.Locale))
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGraphResponseBytes))
		resp.Body.Close()
		if readErr != nil {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): failed reading response", ref.Service, ref.Template, ref.Locale))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			dErr := ClassifyGraphError(resp.StatusCode, resp.Header.Get("Retry-After"), body)
			errs = append(errs, fmt.Sprintf("%s.%s (%s): Graph API error (%s)", ref.Service, ref.Template, ref.Locale, dErr.Detail))
			continue
		}

		var list graphTemplateListResponse
		if err := json.Unmarshal(body, &list); err != nil {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): malformed JSON from Graph API", ref.Service, ref.Template, ref.Locale))
			continue
		}

		var matched *graphTemplate
		for i := range list.Data {
			if list.Data[i].Name == ref.TemplateName && list.Data[i].Language == ref.Language {
				matched = &list.Data[i]
				break
			}
		}
		if matched == nil {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): template %q (%s) not found in WABA", ref.Service, ref.Template, ref.Locale, ref.TemplateName, ref.Language))
			continue
		}
		if !strings.EqualFold(matched.Status, "APPROVED") {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): template %q status is %q, want APPROVED", ref.Service, ref.Template, ref.Locale, ref.TemplateName, matched.Status))
			continue
		}
		if !strings.EqualFold(matched.Category, "AUTHENTICATION") {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): template %q category is %q, want AUTHENTICATION", ref.Service, ref.Template, ref.Locale, ref.TemplateName, matched.Category))
			continue
		}

		hasCopyCode := false
		var remoteExp *int
		for _, comp := range matched.Components {
			if strings.EqualFold(comp.Type, "FOOTER") && comp.CodeExpirationMinutes != nil {
				v := *comp.CodeExpirationMinutes
				remoteExp = &v
			}
			if strings.EqualFold(comp.Type, "BUTTONS") {
				for _, btn := range comp.Buttons {
					t := strings.ToUpper(btn.Type)
					otp := strings.ToUpper(btn.OTPType)
					if (t == "OTP" && otp == "COPY_CODE") || t == "URL" {
						hasCopyCode = true
					}
				}
			}
		}
		if !hasCopyCode {
			errs = append(errs, fmt.Sprintf("%s.%s (%s): template %q does not have a copy-code OTP button", ref.Service, ref.Template, ref.Locale, ref.TemplateName))
			continue
		}

		var warnings []string
		if ref.CodeExpirationMinutes > 0 && remoteExp != nil && *remoteExp != ref.CodeExpirationMinutes {
			warnings = append(warnings, fmt.Sprintf("declared code_expiration_minutes=%d differs from Meta template=%d", ref.CodeExpirationMinutes, *remoteExp))
		}

		results = append(results, OnlineTemplateCheckResult{
			Service:               ref.Service,
			Template:              ref.Template,
			Locale:                ref.Locale,
			TemplateName:          ref.TemplateName,
			Language:              ref.Language,
			Status:                matched.Status,
			Category:              matched.Category,
			TTLSeconds:            matched.MessageSendTTLSeconds,
			CodeExpirationMinutes: remoteExp,
			Warnings:              warnings,
		})
	}

	if len(errs) > 0 {
		return results, errors.New(strings.Join(errs, "; "))
	}
	return results, nil
}
