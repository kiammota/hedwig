package gateway_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/delivery/catalog"
	"hedwig/internal/delivery/whatsapp/evolution"
	"hedwig/internal/gateway"
	"hedwig/internal/store/memory"
)

const (
	testWAAppSecret   = "test-whatsapp-app-secret"
	testWAVerifyToken = "test-whatsapp-verify-token"
)

type fakeWhatsAppSender struct {
	mu         sync.Mutex
	requests   []core.SendRequest
	sendFn     func(context.Context, core.SendRequest) (core.SendResult, error)
	provider   string
	connDown   bool
	connHealth *evolution.HealthCache
}

func (f *fakeWhatsAppSender) Channel() core.Channel {
	return core.ChannelWhatsApp
}

func (f *fakeWhatsAppSender) Provider() string {
	if f.provider != "" {
		return f.provider
	}
	return "meta"
}

func (f *fakeWhatsAppSender) ConnectionDown() bool {
	if f.connHealth != nil {
		return f.connHealth.ConnectionDown()
	}
	return f.connDown
}

func (f *fakeWhatsAppSender) Send(ctx context.Context, req core.SendRequest) (core.SendResult, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	fn := f.sendFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return core.SendResult{ProviderMessageID: "wamid.test.123"}, nil
}

func (f *fakeWhatsAppSender) lastRequest() (core.SendRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return core.SendRequest{}, false
	}
	return f.requests[len(f.requests)-1], true
}

func writeTestWhatsAppCatalog(t *testing.T, extra string) *catalog.Catalog {
	t.Helper()
	dir := t.TempDir()
	content := `service: alpha
default_locale: en-US
templates:
  login:
    whatsapp:
      en-US:
        template_name: auth_login_en
        language: en_US
        code_expiration_minutes: 5
      pt-BR:
        template_name: auth_login_pt
        language: pt_BR
  short_wa:
    whatsapp:
      en-US:
        template_name: auth_short_en
        language: en_US
` + extra
	if err := os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte(content), 0o600); err != nil {
		t.Fatalf("write template file: %v", err)
	}
	cat, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	return cat
}

func signWebhookPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func postSignedWebhook(t *testing.T, handler http.Handler, secret string, body []byte) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/hedwig/webhooks/whatsapp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("X-Hub-Signature-256", signWebhookPayload(secret, body))
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec.Code, out
}

func TestSendWhatsAppSuccessAndDeliveryStatusLookup(t *testing.T) {
	store := newTestMemStore()
	cat := writeTestWhatsAppCatalog(t, "")
	sender := &fakeWhatsAppSender{}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	h := gateway.NewServer(
		store,
		testLimits(),
		testAdminToken,
		gateway.WithTemplates(cat),
		gateway.WithWhatsAppSender(sender),
		gateway.WithWhatsAppWebhooks(testWAAppSecret, testWAVerifyToken),
		gateway.WithClock(func() time.Time { return now }),
	)

	status, body := serviceRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "user@example.com",
		"to": "+5511999990001",
		"regex": "[0-9]{6}",
		"template": "login"
	}`)
	if status != http.StatusOK {
		t.Fatalf("send whatsapp = %d %v", status, body)
	}
	if body["sent"] != true || body["channel"] != "whatsapp" || body["status"] != "accepted" {
		t.Fatalf("unexpected response: %v", body)
	}
	if _, hasCode := body["code"]; hasCode {
		t.Fatalf("response must never expose verification code: %v", body)
	}
	deliveryID, _ := body["delivery_id"].(string)
	if deliveryID == "" {
		t.Fatalf("missing delivery_id: %v", body)
	}

	req, ok := sender.lastRequest()
	if !ok {
		t.Fatal("expected sender to be called")
	}
	if req.To != "+5511999990001" || req.TemplateName != "auth_login_en" || req.Language != "en_US" || req.CodeExpirationMins != 5 {
		t.Fatalf("unexpected send request: %+v", req)
	}
	if !regexp.MustCompile(`^\d{6}$`).MatchString(req.Code) {
		t.Fatalf("expected 6-digit code, got %q", req.Code)
	}

	// Delivery lookup succeeds for alpha and returns 404 for beta.
	status, deliv := serviceRequest(t, h, http.MethodGet, "/hedwig/deliveries/"+deliveryID, "")
	if status != http.StatusOK || deliv["delivery_id"] != deliveryID || deliv["status"] != "accepted" {
		t.Fatalf("get delivery = %d %v", status, deliv)
	}
	status, _, _ = doRequest(t, h, http.MethodGet, "/hedwig/deliveries/"+deliveryID, "", testBetaKey)
	if status != http.StatusNotFound {
		t.Fatalf("cross-service delivery lookup = %d, want 404", status)
	}

	// Returned code validates once.
	status, val := serviceRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"user@example.com","code":"`+req.Code+`"}`)
	if status != http.StatusOK || val["valid"] != true {
		t.Fatalf("validate = %d %v", status, val)
	}
}

func TestSendWhatsAppExpirationAlignmentAndCooldown(t *testing.T) {
	store := newTestMemStore()
	cat := writeTestWhatsAppCatalog(t, "")
	sender := &fakeWhatsAppSender{}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	h := gateway.NewServer(
		store,
		testLimits(),
		testAdminToken,
		gateway.WithTemplates(cat),
		gateway.WithWhatsAppSender(sender),
		gateway.WithClock(func() time.Time { return now }),
	)

	// login template declares code_expiration_minutes: 5 -> 299s must fail with 400.
	status, body := serviceRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "u1",
		"to": "+5511999990002",
		"regex": "[0-9]{6}",
		"expiration_seconds": 301,
		"template": "login"
	}`)
	if status != http.StatusBadRequest {
		t.Fatalf("shorter than template expiration = %d %v, want 400", status, body)
	}

	// Default expiration on login (default is 300s, matches 5m = 300s).
	status, body = serviceRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "u1",
		"to": "+5511999990002",
		"regex": "[0-9]{6}",
		"template": "login"
	}`)
	if status != http.StatusOK {
		t.Fatalf("first send = %d %v", status, body)
	}
	firstReq, _ := sender.lastRequest()

	// Immediate second send hits cooldown (429 + Retry-After) and preserves the first code.
	now = now.Add(10 * time.Second)
	status, rlBody, hdr := doRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "u1",
		"to": "+5511999990002",
		"regex": "[0-9]{6}",
		"template": "login"
	}`, testAlphaKey)
	if status != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" {
		t.Fatalf("cooldown = %d %v Retry-After=%q", status, rlBody, hdr.Get("Retry-After"))
	}

	status, val := serviceRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"u1","code":"`+firstReq.Code+`"}`)
	if status != http.StatusOK || val["valid"] != true {
		t.Fatalf("original code must remain valid after 429: %d %v", status, val)
	}
}

func TestSendWhatsAppErrorMappingAndRollBack(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantRetry  bool
	}{
		{
			name:       "recipient",
			err:        &core.DeliveryError{Kind: core.ErrorKindRecipient, ProviderCode: 131026, Detail: "not on whatsapp"},
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:       "throttled",
			err:        &core.DeliveryError{Kind: core.ErrorKindThrottled, Retryable: true, RetryAfter: 12 * time.Second, ProviderCode: 130429, Detail: "rate limit"},
			wantStatus: http.StatusServiceUnavailable,
			wantRetry:  true,
		},
		{
			name:       "transient",
			err:        &core.DeliveryError{Kind: core.ErrorKindTransient, Retryable: true, ProviderCode: 131016, Detail: "service unavailable"},
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "rejected",
			err:        &core.DeliveryError{Kind: core.ErrorKindRejected, ProviderCode: 132000, Detail: "template mismatch"},
			wantStatus: http.StatusBadGateway,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestMemStore()
			cat := writeTestWhatsAppCatalog(t, "")
			sender := &fakeWhatsAppSender{
				sendFn: func(context.Context, core.SendRequest) (core.SendResult, error) {
					return core.SendResult{}, tc.err
				},
			}
			h := gateway.NewServer(store, testLimits(), testAdminToken, gateway.WithTemplates(cat), gateway.WithWhatsAppSender(sender))

			status, _, hdr := doRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
				"owner": "u-err",
				"to": "+5511999990003",
				"regex": "[0-9]{6}",
				"template": "login"
			}`, testAlphaKey)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", status, tc.wantStatus)
			}
			if tc.wantRetry && hdr.Get("Retry-After") == "" {
				t.Fatal("expected Retry-After header")
			}

			// Rolled-back code must not exist.
			found, _ := store.Delete(context.Background(), "alpha", "u-err")
			if found {
				t.Fatal("expected failed send to roll back stored code")
			}
		})
	}
}

func TestWhatsAppWebhookVerifySignatureStatusAndReported(t *testing.T) {
	store := newTestMemStore()
	cat := writeTestWhatsAppCatalog(t, "")
	msgSeq := 0
	sender := &fakeWhatsAppSender{
		sendFn: func(context.Context, core.SendRequest) (core.SendResult, error) {
			msgSeq++
			if msgSeq == 1 {
				return core.SendResult{ProviderMessageID: "wamid.msg1"}, nil
			}
			return core.SendResult{ProviderMessageID: "wamid.msg2"}, nil
		},
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	h := gateway.NewServer(
		store,
		testLimits(),
		testAdminToken,
		gateway.WithTemplates(cat),
		gateway.WithWhatsAppSender(sender),
		gateway.WithWhatsAppWebhooks(testWAAppSecret, testWAVerifyToken),
		gateway.WithClock(func() time.Time { return now }),
	)

	// Verification challenge.
	req := httptest.NewRequest(http.MethodGet, "/hedwig/webhooks/whatsapp?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=abc", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong verify token = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/hedwig/webhooks/whatsapp?hub.mode=subscribe&hub.verify_token="+testWAVerifyToken+"&hub.challenge=chal123", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "chal123" {
		t.Fatalf("valid verify = %d %q", rec.Code, rec.Body.String())
	}

	// Send first message.
	status, sendResp := serviceRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "u-wh",
		"to": "+5511999990004",
		"regex": "[0-9]{6}",
		"template": "login"
	}`)
	if status != http.StatusOK {
		t.Fatalf("send1 = %d %v", status, sendResp)
	}
	delivID1 := sendResp["delivery_id"].(string)
	code1 := sender.requests[0].Code

	// Invalid signature -> 401.
	badBody := []byte(`{"object":"whatsapp_business_account","entry":[]}`)
	req = httptest.NewRequest(http.MethodPost, "/hedwig/webhooks/whatsapp", bytes.NewReader(badBody))
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature = %d, want 401", rec.Code)
	}

	// Progress status: delivered -> out-of-order sent (ignored) -> read.
	deliveredPayload := []byte(`{
		"object":"whatsapp_business_account",
		"entry":[{"changes":[{"field":"messages","value":{"statuses":[{"id":"wamid.msg1","status":"delivered"}]}}]}]
	}`)
	if code, _ := postSignedWebhook(t, h, testWAAppSecret, deliveredPayload); code != http.StatusOK {
		t.Fatalf("delivered webhook = %d", code)
	}
	_, deliv := serviceRequest(t, h, http.MethodGet, "/hedwig/deliveries/"+delivID1, "")
	if deliv["status"] != "delivered" {
		t.Fatalf("status = %v, want delivered", deliv["status"])
	}

	sentPayload := []byte(`{
		"object":"whatsapp_business_account",
		"entry":[{"changes":[{"field":"messages","value":{"statuses":[{"id":"wamid.msg1","status":"sent"}]}}]}]
	}`)
	if code, _ := postSignedWebhook(t, h, testWAAppSecret, sentPayload); code != http.StatusOK {
		t.Fatalf("out-of-order sent webhook = %d", code)
	}
	_, deliv = serviceRequest(t, h, http.MethodGet, "/hedwig/deliveries/"+delivID1, "")
	if deliv["status"] != "delivered" {
		t.Fatalf("out-of-order status regressed to %v", deliv["status"])
	}

	// Button DID_NOT_REQUEST_CODE marks reported and invalidates code1.
	reportedPayload := []byte(`{
		"object":"whatsapp_business_account",
		"entry":[{"changes":[{"field":"messages","value":{"messages":[{"type":"button","context":{"id":"wamid.msg1"},"button":{"payload":"DID_NOT_REQUEST_CODE"}}]}}]}]
	}`)
	if code, _ := postSignedWebhook(t, h, testWAAppSecret, reportedPayload); code != http.StatusOK {
		t.Fatalf("reported webhook = %d", code)
	}
	_, deliv = serviceRequest(t, h, http.MethodGet, "/hedwig/deliveries/"+delivID1, "")
	if deliv["status"] != "reported" {
		t.Fatalf("status = %v, want reported", deliv["status"])
	}
	_, val := serviceRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"u-wh","code":"`+code1+`"}`)
	if val["valid"] != false {
		t.Fatalf("reported code must be invalidated, got %v", val)
	}

	// Now advance clock past cooldown, send msg2, then replace code via /codegen before a late failed webhook for msg2 arrives.
	now = now.Add(2 * time.Minute)
	status, _ = serviceRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "u-wh",
		"to": "+5511999990004",
		"regex": "[0-9]{6}",
		"template": "login"
	}`)
	if status != http.StatusOK {
		t.Fatalf("send2 = %d", status)
	}
	_, newCodeResp := serviceRequest(t, h, http.MethodPost, "/hedwig", `{"owner":"u-wh","regex":"[0-9]{6}"}`)
	newCode := newCodeResp["code"].(string)

	failedMsg2 := []byte(`{
		"object":"whatsapp_business_account",
		"entry":[{"changes":[{"field":"messages","value":{"statuses":[{"id":"wamid.msg2","status":"failed","errors":[{"code":131026}]}]}}]}]
	}`)
	if code, _ := postSignedWebhook(t, h, testWAAppSecret, failedMsg2); code != http.StatusOK {
		t.Fatalf("failed webhook = %d", code)
	}
	// New replacement code must NOT be deleted by msg2's stale generation failure!
	_, val = serviceRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"u-wh","code":"`+newCode+`"}`)
	if val["valid"] != true {
		t.Fatalf("stale failed webhook deleted newer code generation! got %v", val)
	}

	// Metrics endpoint must include new delivery and webhook counters and constant RouteLabel.
	req = httptest.NewRequest(http.MethodGet, "/hedwig/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	metricsBody := rec.Body.String()
	for _, want := range []string{
		`hedwig_deliveries_total{channel="whatsapp",provider="meta",service="alpha",result="accepted"} 2`,
		`hedwig_delivery_status_total{channel="whatsapp",provider="meta",status="reported"} 1`,
		`hedwig_whatsapp_webhook_events_total{provider="meta",result="invalid_signature"} 1`,
		`hedwig_whatsapp_webhook_events_total{provider="meta",result="processed"} 3`,
	} {
		if !strings.Contains(metricsBody, want) {
			t.Fatalf("metrics missing %q:\n%s", want, metricsBody)
		}
	}
}

func TestWhatsAppLogsRedactCodeAndPhone(t *testing.T) {
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	defer slog.SetDefault(prev)

	store := memory.New(core.Service{Name: "alpha", KeyHash: core.HashServiceKey(testAlphaKey), Active: true})
	cat := writeTestWhatsAppCatalog(t, "")
	sender := &fakeWhatsAppSender{}
	h := gateway.NewServer(store, testLimits(), testAdminToken, gateway.WithTemplates(cat), gateway.WithWhatsAppSender(sender))

	phone := "+5511987654321"
	status, _ := serviceRequest(t, h, http.MethodPost, "/hedwig/send/whatsapp", `{
		"owner": "u-log",
		"to": "`+phone+`",
		"regex": "[0-9]{6}",
		"template": "login"
	}`)
	if status != http.StatusOK {
		t.Fatalf("send = %d", status)
	}
	req, _ := sender.lastRequest()
	logs := logBuf.String()
	if strings.Contains(logs, req.Code) {
		t.Fatalf("logs leaked verification code %q:\n%s", req.Code, logs)
	}
	if strings.Contains(logs, phone) {
		t.Fatalf("logs leaked full phone number %q:\n%s", phone, logs)
	}
}

func TestRouteLabelWhatsAppRoutes(t *testing.T) {
	r1 := httptest.NewRequest(http.MethodPost, "/hedwig/send/whatsapp", nil)
	if got := gateway.RouteLabel(r1); got != "POST /hedwig/send/whatsapp" {
		t.Fatalf("RouteLabel = %q", got)
	}
	r2 := httptest.NewRequest(http.MethodGet, "/hedwig/deliveries/deliv-123", nil)
	if got := gateway.RouteLabel(r2); got != "GET /hedwig/deliveries/{delivery_id}" {
		t.Fatalf("RouteLabel = %q", got)
	}
	r3 := httptest.NewRequest(http.MethodPost, "/hedwig/webhooks/whatsapp", nil)
	if got := gateway.RouteLabel(r3); got != "POST /hedwig/webhooks/whatsapp" {
		t.Fatalf("RouteLabel = %q", got)
	}
}
