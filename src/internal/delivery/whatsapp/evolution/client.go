package evolution

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"codegen/internal/core"
)

const (
	maxResponseBytes = 1 << 20 // 1 MiB
	userAgent        = "hedwig"
)

// Config configures the Evolution API v2 WhatsApp sender.
type Config struct {
	URL           string
	APIKey        string
	Instance      string
	WebhookSecret string
	Timeout       time.Duration
	DelayMS       int
}

// Sender sends WhatsApp text verification messages through Evolution API v2.
type Sender struct {
	baseURL  string
	apiKey   string
	instance string
	timeout  time.Duration
	delayMS  int
	client   *http.Client
	health   *HealthCache
}

// NewSender constructs a validated Evolution API v2 Sender.
func NewSender(cfg *Config, health *HealthCache) (*Sender, error) {
	if cfg == nil || strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.Instance) == "" {
		return nil, errors.New("evolution URL, API key, and instance are required")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Sender{
		baseURL:  strings.TrimRight(strings.TrimSpace(cfg.URL), "/"),
		apiKey:   strings.TrimSpace(cfg.APIKey),
		instance: strings.TrimSpace(cfg.Instance),
		timeout:  timeout,
		delayMS:  cfg.DelayMS,
		client:   client,
		health:   health,
	}, nil
}

func (s *Sender) Channel() core.Channel { return core.ChannelWhatsApp }
func (s *Sender) Provider() string      { return "evolution" }

// ConnectionDown reports whether the cached Evolution instance state is known and not open.
func (s *Sender) ConnectionDown() bool {
	if s == nil || s.health == nil {
		return false
	}
	return s.health.ConnectionDown()
}

type sendTextRequest struct {
	Number string `json:"number"`
	Text   string `json:"text"`
	Delay  int    `json:"delay,omitempty"`
}

type sendTextResponse struct {
	Key struct {
		ID string `json:"id"`
	} `json:"key"`
	Status string `json:"status"`
}

// Send delivers a plain-text verification message via Evolution API v2 POST /message/sendText/{instance}.
func (s *Sender) Send(ctx context.Context, req core.SendRequest) (core.SendResult, error) {
	if s.ConnectionDown() {
		return core.SendResult{}, &core.DeliveryError{
			Kind:   core.ErrorKindConfig,
			Detail: "whatsapp connection is down",
		}
	}

	sendCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	payload := sendTextRequest{
		Number: strings.TrimPrefix(req.To, "+"),
		Text:   req.Text,
		Delay:  s.delayMS,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return core.SendResult{}, fmt.Errorf("marshal evolution payload: %w", err)
	}

	endpoint := s.baseURL + "/message/sendText/" + url.PathEscape(s.instance)
	httpReq, err := http.NewRequestWithContext(sendCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return core.SendResult{}, &core.DeliveryError{Kind: core.ErrorKindConfig, Detail: "invalid evolution endpoint"}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("apikey", s.apiKey)
	httpReq.Header.Set("User-Agent", userAgent)
	if req.ScenarioHint != "" {
		httpReq.Header.Set("X-Hedwig-Fake-Scenario", req.ScenarioHint)
	}

	resp, err := s.client.Do(httpReq)
	if err != nil {
		return core.SendResult{}, classifyTransportError(err)
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr != nil {
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "failed to read evolution response",
		}
	}
	if len(respBody) > maxResponseBytes {
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "evolution response exceeded size limit",
		}
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return core.SendResult{}, classifyHTTPError(resp.StatusCode, respBody)
	}

	var parsed sendTextResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return core.SendResult{}, &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "evolution returned non-JSON success response",
		}
	}
	if strings.TrimSpace(parsed.Key.ID) == "" {
		return core.SendResult{}, &core.DeliveryError{
			Kind:   core.ErrorKindRejected,
			Detail: "evolution response missing key.id",
		}
	}

	return core.SendResult{ProviderMessageID: parsed.Key.ID}, nil
}

type connectionStateResponse struct {
	Instance struct {
		InstanceName string `json:"instanceName"`
		State        string `json:"state"`
	} `json:"instance"`
}

// FetchConnectionState queries GET /instance/connectionState/{instance} and returns the state (e.g. "open", "close", "connecting").
func (s *Sender) FetchConnectionState(ctx context.Context) (string, error) {
	endpoint := s.baseURL + "/instance/connectionState/" + url.PathEscape(s.instance)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("invalid evolution connectionState URL")
	}
	req.Header.Set("apikey", s.apiKey)
	req.Header.Set("User-Agent", userAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", classifyTransportError(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", errors.New("failed to read connectionState response")
	}
	if resp.StatusCode != http.StatusOK {
		return "", classifyHTTPError(resp.StatusCode, body)
	}
	var parsed connectionStateResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", errors.New("invalid connectionState JSON response")
	}
	state := strings.ToLower(strings.TrimSpace(parsed.Instance.State))
	if state == "" {
		return "", errors.New("connectionState response missing instance.state")
	}
	return state, nil
}
