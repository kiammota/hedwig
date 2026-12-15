package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/delivery/catalog"
	"hedwig/internal/delivery/whatsapp/evolution"
	"hedwig/internal/gateway"
	"hedwig/internal/store/memory"
)

func TestOneRequestWhatsAppSendWithEvolutionAndValidate(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	cat := catalog.NewEmpty()
	cat.SetWhatsAppDefaults(catalog.WhatsAppDefaults{
		Provider:            "evolution",
		AllowDefaults:       true,
		DefaultLocale:       "en",
		ConfiguredProviders: map[string]bool{"evolution": true},
	})

	evoHealth := evolution.NewHealthCache(func() time.Time { return now })
	evoSender := &fakeWhatsAppSender{provider: "evolution", connHealth: evoHealth}
	evoHealth.Update("open")

	h := gateway.NewServer(
		st,
		core.DefaultLimits(),
		testAdminToken,
		gateway.WithTemplates(cat),
		gateway.WithEvolutionSender(evoSender),
		gateway.WithEvolutionWebhooks("evo-wh-secret", "my-secret-instance"),
		gateway.WithEvolutionHealth(evoHealth),
		gateway.WithConsoleAuth("admin", "console-pass-123"),
		gateway.WithConsoleDiagnostics(gateway.ConsoleDiagnostics{
			AppVersion:                "2.2.0",
			WhatsAppSendingEnabled:    true,
			WhatsAppDefaultProvider:   "evolution",
			WhatsAppProviderSource:    "auto",
			WhatsAppAllowDefaults:     true,
			WhatsAppDefaultLocale:     "en",
			WhatsAppEvolutionEnabled:  true,
			WhatsAppEvolutionWebhooks: true,
		}),
		gateway.WithClock(func() time.Time { return now }),
	)

	_, key, err := core.NewServices(st, func() time.Time { return now }).Create(context.Background(), "alpha", "Alpha App")
	if err != nil {
		t.Fatal(err)
	}

	// One-request send with only owner and to.
	req := httptest.NewRequest(http.MethodPost, "/hedwig/send/whatsapp", bytes.NewBufferString(`{"owner":"user-1","to":"+5511999990001","regex":"[0-9]{6}"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("send status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var sendResp struct {
		Provider   string `json:"provider"`
		DeliveryID string `json:"delivery_id"`
		Sent       bool   `json:"sent"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&sendResp); err != nil {
		t.Fatal(err)
	}
	if sendResp.Provider != "evolution" || !sendResp.Sent || sendResp.DeliveryID == "" {
		t.Fatalf("unexpected send response: %+v", sendResp)
	}

	sentReq, ok := evoSender.lastRequest()
	if !ok || sentReq.Code == "" || !strings.Contains(sentReq.Text, sentReq.Code) {
		t.Fatalf("expected rendered text containing code, got %+v", sentReq)
	}

	// Validate code works normally.
	valReq := httptest.NewRequest(http.MethodPost, "/hedwig/validate", bytes.NewBufferString(`{"owner":"user-1","code":"`+sentReq.Code+`"}`))
	valReq.Header.Set("Authorization", "Bearer "+key)
	valReq.Header.Set("Content-Type", "application/json")
	valRec := httptest.NewRecorder()
	h.ServeHTTP(valRec, valReq)
	if valRec.Code != http.StatusOK || !strings.Contains(valRec.Body.String(), `"valid":true`) {
		t.Fatalf("validate = %d %s", valRec.Code, valRec.Body.String())
	}

	// Webhook updates delivery status and connection state.
	whBad := httptest.NewRequest(http.MethodPost, "/hedwig/webhooks/evolution", bytes.NewBufferString(`{}`))
	whBad.Header.Set("X-Hedwig-Webhook-Secret", "wrong")
	whBadRec := httptest.NewRecorder()
	h.ServeHTTP(whBadRec, whBad)
	if whBadRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad webhook secret, got %d", whBadRec.Code)
	}

	whOK := httptest.NewRequest(http.MethodPost, "/hedwig/webhooks/evolution", bytes.NewBufferString(`{
		"event": "messages.update",
		"instance": "my-secret-instance",
		"apikey": "inst-key-secret",
		"data": {"keyId": "wamid.test.123", "status": "DELIVERY_ACK"}
	}`))
	whOK.Header.Set("X-Hedwig-Webhook-Secret", "evo-wh-secret")
	whOKRec := httptest.NewRecorder()
	h.ServeHTTP(whOKRec, whOK)
	if whOKRec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d %s", whOKRec.Code, whOKRec.Body.String())
	}

	// Delivery record has provider="evolution" and status="delivered".
	getReq := httptest.NewRequest(http.MethodGet, "/hedwig/deliveries/"+sendResp.DeliveryID, nil)
	getReq.Header.Set("Authorization", "Bearer "+key)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"provider":"evolution"`) || !strings.Contains(getRec.Body.String(), `"status":"delivered"`) {
		t.Fatalf("getDelivery = %d %s", getRec.Code, getRec.Body.String())
	}

	// Connection update sets gauge to 0 and never leaks instance name or secrets.
	whConn := httptest.NewRequest(http.MethodPost, "/hedwig/webhooks/evolution", bytes.NewBufferString(`{
		"event": "connection.update",
		"instance": "my-secret-instance",
		"data": {"state": "close"}
	}`))
	whConn.Header.Set("X-Hedwig-Webhook-Secret", "evo-wh-secret")
	whConnRec := httptest.NewRecorder()
	h.ServeHTTP(whConnRec, whConn)
	if whConnRec.Code != http.StatusOK {
		t.Fatalf("connection.update = %d", whConnRec.Code)
	}

	mReq := httptest.NewRequest(http.MethodGet, "/hedwig/metrics", nil)
	mReq.Header.Set("Authorization", "Bearer "+testAdminToken)
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), "hedwig_evolution_connection_up 0") {
		t.Fatalf("metrics missing evolution gauge 0: %d %s", mRec.Code, mRec.Body.String())
	}

	// Console overview & settings must never contain instance name or secrets.
	for _, path := range []string{"/hedwig/console/api/overview", "/hedwig/console/api/settings"} {
		cReq := httptest.NewRequest(http.MethodGet, path, nil)
		cReq.Header.Set("Authorization", "Bearer "+testAdminToken)
		cRec := httptest.NewRecorder()
		h.ServeHTTP(cRec, cReq)
		body := cRec.Body.String()
		if cRec.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, cRec.Code, body)
		}
		for _, secret := range []string{"my-secret-instance", "evo-wh-secret", "inst-key-secret"} {
			if strings.Contains(body, secret) {
				t.Fatalf("%s leaked %q", path, secret)
			}
		}
	}

	// When connection is down, SendWhatsApp fails fast with 503.
	downReq := httptest.NewRequest(http.MethodPost, "/hedwig/send/whatsapp", bytes.NewBufferString(`{"owner":"user-2","to":"+5511999990002","regex":"[0-9]{6}"}`))
	downReq.Header.Set("Authorization", "Bearer "+key)
	downReq.Header.Set("Content-Type", "application/json")
	downRec := httptest.NewRecorder()
	h.ServeHTTP(downRec, downReq)
	if downRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when Evolution connection is down, got %d %s", downRec.Code, downRec.Body.String())
	}
}

func TestEvolutionMaxPerMinuteCeilingAndSideBySideProviders(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 12, 14, 12, 0, 10, 0, time.UTC)

	limits := core.DefaultLimits()
	limits.EvolutionMaxPerMinute = 1
	limits.SendCooldownSeconds = 0

	cat := catalog.NewEmpty()
	cat.SetWhatsAppDefaults(catalog.WhatsAppDefaults{
		Provider:            "evolution",
		AllowDefaults:       true,
		DefaultLocale:       "en",
		ConfiguredProviders: map[string]bool{"meta": true, "evolution": true},
	})

	metaSender := &fakeWhatsAppSender{provider: "meta"}
	evoSender := &fakeWhatsAppSender{provider: "evolution"}

	h := gateway.NewServer(
		st,
		limits,
		testAdminToken,
		gateway.WithTemplates(cat),
		gateway.WithWhatsAppSender(metaSender),
		gateway.WithEvolutionSender(evoSender),
		gateway.WithClock(func() time.Time { return now }),
	)

	_, key, err := core.NewServices(st, func() time.Time { return now }).Create(context.Background(), "beta", "Beta App")
	if err != nil {
		t.Fatal(err)
	}

	// First Evolution send succeeds.
	r1 := httptest.NewRequest(http.MethodPost, "/hedwig/send/whatsapp", bytes.NewBufferString(`{"owner":"o1","to":"+5511999990001","regex":"[0-9]{6}"}`))
	r1.Header.Set("Authorization", "Bearer "+key)
	r1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("1st send = %d %s", rec1.Code, rec1.Body.String())
	}

	// Second Evolution send in same minute hits EvolutionMaxPerMinute -> 503 with Retry-After.
	r2 := httptest.NewRequest(http.MethodPost, "/hedwig/send/whatsapp", bytes.NewBufferString(`{"owner":"o2","to":"+5511999990002","regex":"[0-9]{6}"}`))
	r2.Header.Set("Authorization", "Bearer "+key)
	r2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on evolution_max_per_minute, got %d %s", rec2.Code, rec2.Body.String())
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 503")
	}
	// Verify no failover to Meta occurred.
	if _, ok := metaSender.lastRequest(); ok {
		t.Fatal("unexpected failover to Meta sender")
	}
}
