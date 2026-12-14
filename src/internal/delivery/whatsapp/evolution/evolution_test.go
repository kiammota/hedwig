package evolution_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"codegen/internal/core"
	"codegen/internal/delivery/whatsapp/evolution"
)

func TestEvolutionSendSuccessAndErrors(t *testing.T) {
	var gotAPIKey string
	var gotPath string
	var gotBody map[string]any
	statusCode := http.StatusCreated
	respBody := `{"key":{"id":"3EB0ABC123"},"status":"PENDING"}`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("apikey")
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(respBody))
	}))
	defer ts.Close()

	health := evolution.NewHealthCache(time.Now)
	sender, err := evolution.NewSender(&evolution.Config{
		URL:      ts.URL,
		APIKey:   "inst-secret-key",
		Instance: "my-inst",
		Timeout:  3 * time.Second,
		DelayMS:  250,
	}, health)
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	if sender.Channel() != core.ChannelWhatsApp || sender.Provider() != "evolution" {
		t.Fatalf("unexpected channel/provider: %s / %s", sender.Channel(), sender.Provider())
	}

	res, err := sender.Send(context.Background(), core.SendRequest{
		To:   "+5511999990001",
		Code: "123456",
		Text: "Your verification code is 123456.",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.ProviderMessageID != "3EB0ABC123" {
		t.Fatalf("ProviderMessageID = %q, want 3EB0ABC123", res.ProviderMessageID)
	}
	if gotAPIKey != "inst-secret-key" {
		t.Fatalf("apikey header = %q", gotAPIKey)
	}
	if gotPath != "/message/sendText/my-inst" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotBody["number"] != "5511999990001" {
		t.Fatalf("number = %v, want 5511999990001 without +", gotBody["number"])
	}
	if gotBody["delay"] != float64(250) {
		t.Fatalf("delay = %v, want 250", gotBody["delay"])
	}

	cases := []struct {
		name string
		code int
		body string
		kind core.DeliveryErrorKind
	}{
		{"auth", http.StatusUnauthorized, `{"status":401}`, core.ErrorKindConfig},
		{"not_on_wa", http.StatusBadRequest, `{"response":{"message":[{"exists":false}]}}`, core.ErrorKindRecipient},
		{"rejected", http.StatusBadRequest, `{"message":"bad payload"}`, core.ErrorKindRejected},
		{"throttled", http.StatusTooManyRequests, `{"message":"slow down"}`, core.ErrorKindThrottled},
		{"unavailable", http.StatusServiceUnavailable, `{"message":"closed"}`, core.ErrorKindTransient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statusCode = tc.code
			respBody = tc.body
			_, err := sender.Send(context.Background(), core.SendRequest{
				To:   "+5511999990001",
				Text: "code",
			})
			var dErr *core.DeliveryError
			if !errors.As(err, &dErr) {
				t.Fatalf("expected DeliveryError, got %v", err)
			}
			if dErr.Kind != tc.kind {
				t.Fatalf("Kind = %v, want %v", dErr.Kind, tc.kind)
			}
		})
	}
}

func TestEvolutionConnectionStateAndHealthCache(t *testing.T) {
	state := "open"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/instance/connectionState/my-inst" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"instance":{"instanceName":"my-inst","state":"` + state + `"}}`))
	}))
	defer ts.Close()

	health := evolution.NewHealthCache(time.Now)
	sender, err := evolution.NewSender(&evolution.Config{
		URL:      ts.URL,
		APIKey:   "key",
		Instance: "my-inst",
	}, health)
	if err != nil {
		t.Fatal(err)
	}

	got, err := sender.FetchConnectionState(context.Background())
	if err != nil || got != "open" {
		t.Fatalf("FetchConnectionState = %q, %v", got, err)
	}
	health.Update("close")
	if !health.ConnectionDown() || !sender.ConnectionDown() {
		t.Fatal("expected ConnectionDown() == true when state is close")
	}
	health.Update("open")
	if health.ConnectionDown() || sender.ConnectionDown() {
		t.Fatal("expected ConnectionDown() == false when state is open")
	}
}

func TestEvolutionWebhookVerifyAndParse(t *testing.T) {
	if !evolution.VerifySecret("sec-123", "sec-123") {
		t.Fatal("expected VerifySecret true")
	}
	if evolution.VerifySecret("sec-123", "wrong") || evolution.VerifySecret("", "a") {
		t.Fatal("expected VerifySecret false")
	}

	raw := `{
		"event": "MESSAGES_UPDATE",
		"instance": "my-inst",
		"apikey": "should-never-leak",
		"data": [
			{"keyId": "MSG1", "status": "SERVER_ACK"},
			{"key": {"id": "MSG2"}, "status": "DELIVERY_ACK"},
			{"keyId": "MSG3", "status": "READ"},
			{"keyId": "MSG4", "status": "ERROR"}
		]
	}`
	batch, err := evolution.ParseWebhook([]byte(raw), "my-inst")
	if err != nil {
		t.Fatalf("ParseWebhook: %v", err)
	}
	if len(batch.Statuses) != 4 {
		t.Fatalf("expected 4 statuses, got %d", len(batch.Statuses))
	}
	if batch.Statuses[0].Status != core.StatusSent || batch.Statuses[1].Status != core.StatusDelivered ||
		batch.Statuses[2].Status != core.StatusRead || batch.Statuses[3].Status != core.StatusFailed {
		t.Fatalf("unexpected mapped statuses: %+v", batch.Statuses)
	}

	// Foreign instance ignored
	foreign, err := evolution.ParseWebhook([]byte(strings.ReplaceAll(raw, "my-inst", "other-inst")), "my-inst")
	if err != nil || !foreign.IgnoredInstance {
		t.Fatalf("expected IgnoredInstance=true, got %+v, err=%v", foreign, err)
	}

	// Connection update
	cuRaw := `{"event":"connection.update","instance":"my-inst","data":{"state":"close"}}`
	cuBatch, err := evolution.ParseWebhook([]byte(cuRaw), "my-inst")
	if err != nil || cuBatch.ConnectionState != "close" {
		t.Fatalf("expected ConnectionState=close, got %+v, err=%v", cuBatch, err)
	}
}
