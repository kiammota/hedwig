package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"codegen/internal/core"
)

func TestSenderPayloadShapeAndSuccess(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v27.0/123456/messages" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.HBgLNTU3NDk5OTk5OTk5ORUCABIYFjNB"}]}`))
	}))
	defer srv.Close()

	sender, err := NewSender(&Config{
		AccessToken:   "secret-token",
		PhoneNumberID: "123456",
		APIVersion:    "v27.0",
		APIBaseURL:    srv.URL,
		Timeout:       2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := sender.Send(context.Background(), core.SendRequest{
		To:           "+5574999999999",
		Code:         "084291",
		TemplateName: "gavion_login_code",
		Language:     "pt_BR",
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if res.ProviderMessageID != "wamid.HBgLNTU3NDk5OTk5OTk5ORUCABIYFjNB" {
		t.Fatalf("unexpected wamid: %q", res.ProviderMessageID)
	}
	if gotAuth != "Bearer secret-token" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if gotBody["to"] != "5574999999999" || gotBody["messaging_product"] != "whatsapp" || gotBody["type"] != "template" {
		t.Fatalf("unexpected top-level payload: %+v", gotBody)
	}
	tmpl := gotBody["template"].(map[string]any)
	comps := tmpl["components"].([]any)
	if len(comps) != 2 {
		t.Fatalf("expected 2 components, got %d", len(comps))
	}
	bodyComp := comps[0].(map[string]any)
	btnComp := comps[1].(map[string]any)
	if bodyComp["type"] != "body" || btnComp["type"] != "button" || btnComp["sub_type"] != "url" || btnComp["index"] != "0" {
		t.Fatalf("unexpected components: %+v", comps)
	}
	if bodyComp["parameters"].([]any)[0].(map[string]any)["text"] != "084291" {
		t.Fatal("missing code in body parameter")
	}
	if btnComp["parameters"].([]any)[0].(map[string]any)["text"] != "084291" {
		t.Fatal("missing code in button parameter")
	}
}

func TestSenderMissingMessageIDIn2xxIsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"messages":[]}`))
	}))
	defer srv.Close()

	sender, _ := NewSender(&Config{
		AccessToken:   "tok",
		PhoneNumberID: "123",
		APIVersion:    "v27.0",
		APIBaseURL:    srv.URL,
		Timeout:       2 * time.Second,
	})
	_, err := sender.Send(context.Background(), core.SendRequest{To: "+5574999999999", Code: "123456", TemplateName: "t", Language: "en_US"})
	var dErr *core.DeliveryError
	if !errors.As(err, &dErr) || dErr.Kind != core.ErrorKindTransient {
		t.Fatalf("expected Transient error, got %v", err)
	}
}

func TestClassifyGraphErrorTable(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		code     int
		wantKind core.DeliveryErrorKind
	}{
		{"expired_token", 401, 190, core.ErrorKindConfig},
		{"template_missing", 400, 132001, core.ErrorKindConfig},
		{"template_paused", 400, 132015, core.ErrorKindConfig},
		{"template_disabled", 400, 132016, core.ErrorKindConfig},
		{"param_count", 400, 132000, core.ErrorKindConfig},
		{"param_format", 400, 132012, core.ErrorKindConfig},
		{"not_registered", 400, 133010, core.ErrorKindConfig},
		{"bsuid_rejected", 400, 131062, core.ErrorKindConfig},
		{"undeliverable", 400, 131026, core.ErrorKindRecipient},
		{"test_allowlist", 400, 131030, core.ErrorKindRecipient},
		{"rate_limit_130429", 429, 130429, core.ErrorKindThrottled},
		{"spam_limit_131048", 400, 131048, core.ErrorKindThrottled},
		{"pair_limit_131056", 400, 131056, core.ErrorKindThrottled},
		{"unknown_code_rejected", 400, 999999, core.ErrorKindRejected},
		{"http_500_transient", 500, 0, core.ErrorKindTransient},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body []byte
			if tc.code != 0 {
				body, _ = json.Marshal(map[string]any{
					"error": map[string]any{
						"message":       "err",
						"code":          tc.code,
						"error_subcode": 42,
						"fbtrace_id":    "trace1",
					},
				})
			} else {
				body = []byte(`not json`)
			}
			got := ClassifyGraphError(tc.status, "5", body)
			if got.Kind != tc.wantKind {
				t.Fatalf("code %d status %d => %s, want %s", tc.code, tc.status, got.Kind, tc.wantKind)
			}
		})
	}
}

func TestVerifySignatureAndParseWebhook(t *testing.T) {
	secret := "app-secret-xyz"
	payload := []byte(`{"object":"whatsapp_business_account","entry":[{"changes":[{"value":{"statuses":[{"id":"wamid.1","status":"sent"},{"id":"wamid.2","status":"failed","errors":[{"code":131026}]}],"messages":[{"type":"button","context":{"id":"wamid.3"},"button":{"payload":"DID_NOT_REQUEST_CODE"}}]}}]}]}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !VerifySignature(secret, payload, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifySignature(secret, payload, "sha256=deadbeef") {
		t.Fatal("invalid signature accepted")
	}
	if VerifySignature(secret, payload, "") {
		t.Fatal("empty signature accepted")
	}

	batch, err := ParseWebhook(payload)
	if err != nil {
		t.Fatal(err)
	}
	if batch.IgnoredObject || len(batch.Statuses) != 2 || len(batch.Buttons) != 1 {
		t.Fatalf("unexpected batch: %+v", batch)
	}
	if batch.Statuses[1].ErrorCode == nil || *batch.Statuses[1].ErrorCode != 131026 {
		t.Fatalf("missing error code: %+v", batch.Statuses[1])
	}
	if batch.Buttons[0].ContextMessageID != "wamid.3" {
		t.Fatalf("unexpected button context id: %+v", batch.Buttons[0])
	}
}

func TestVerifyTemplatesOnline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v27.0/waba-1/message_templates" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"name":"gavion_login_code","language":"pt_BR","status":"APPROVED","category":"AUTHENTICATION","message_send_ttl_seconds":300,"components":[{"type":"BODY"},{"type":"FOOTER","code_expiration_minutes":10},{"type":"BUTTONS","buttons":[{"type":"URL"}]}]}]}`))
	}))
	defer srv.Close()

	cfg := &Config{
		AccessToken: "tok",
		WABAID:      "waba-1",
		APIVersion:  "v27.0",
		APIBaseURL:  srv.URL,
		Timeout:     2 * time.Second,
	}
	res, err := VerifyTemplatesOnline(context.Background(), cfg, []TemplateRef{{
		Service:               "gavion",
		Template:              "login",
		Locale:                "pt-BR",
		TemplateName:          "gavion_login_code",
		Language:              "pt_BR",
		CodeExpirationMinutes: 5,
	}})
	if err != nil {
		t.Fatalf("VerifyTemplatesOnline failed: %v", err)
	}
	if len(res) != 1 || len(res[0].Warnings) != 1 {
		t.Fatalf("expected 1 result with expiration mismatch warning, got %+v", res)
	}
}
