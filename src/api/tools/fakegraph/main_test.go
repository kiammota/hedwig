package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFakeGraphSendRecordsMessageAndDispatchesSignedWebhooks(t *testing.T) {
	const appSecret = "fake-secret"
	var mu sync.Mutex
	var statuses []string

	webhookReceiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(appSecret))
		mac.Write(body)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if r.Header.Get("X-Hub-Signature-256") != wantSig {
			t.Errorf("invalid webhook signature: got %q, want %q", r.Header.Get("X-Hub-Signature-256"), wantSig)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var env struct {
			Entry []struct {
				Changes []struct {
					Value struct {
						Statuses []struct {
							Status string `json:"status"`
						} `json:"statuses"`
					} `json:"value"`
				} `json:"changes"`
			} `json:"entry"`
		}
		_ = json.Unmarshal(body, &env)
		for _, e := range env.Entry {
			for _, c := range e.Changes {
				for _, s := range c.Value.Statuses {
					mu.Lock()
					statuses = append(statuses, s.Status)
					mu.Unlock()
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer webhookReceiver.Close()

	fg := newFakeGraphServer("tok", appSecret, webhookReceiver.URL)
	ts := httptest.NewServer(fg.routes())
	defer ts.Close()

	payload := `{
		"messaging_product": "whatsapp",
		"to": "+5511999990000",
		"type": "template",
		"template": {
			"name": "hedwig_auth_login",
			"language": {"code": "en_US"},
			"components": [
				{"type": "body", "parameters": [{"type": "text", "text": "123456"}]},
				{"type": "button", "sub_type": "url", "index": "0", "parameters": [{"type": "text", "text": "123456"}]}
			]
		}
	}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v27.0/pn-1/messages", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	// Verify recorded message via /_fake/messages.
	listResp, err := http.Get(ts.URL + "/_fake/messages")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	defer listResp.Body.Close()
	var listBody struct {
		Messages []recordedMessage `json:"messages"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listBody)
	if len(listBody.Messages) != 1 || listBody.Messages[0].Code != "123456" {
		t.Fatalf("unexpected recorded messages: %+v", listBody.Messages)
	}

	// Wait briefly for async sent + delivered webhooks.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(statuses)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(statuses) != 2 || statuses[0] != "sent" || statuses[1] != "delivered" {
		t.Fatalf("statuses = %v, want [sent delivered]", statuses)
	}
}

func TestFakeGraphScenarioErrors(t *testing.T) {
	fg := newFakeGraphServer("tok", "", "")
	ts := httptest.NewServer(fg.routes())
	defer ts.Close()

	payload := `{
		"messaging_product": "whatsapp",
		"to": "+5511999990000",
		"type": "template",
		"template": {
			"name": "hedwig_auth_login",
			"language": {"code": "en_US"},
			"components": [
				{"type": "body", "parameters": [{"type": "text", "text": "654321"}]},
				{"type": "button", "sub_type": "url", "index": "0", "parameters": [{"type": "text", "text": "654321"}]}
			]
		}
	}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v27.0/pn-1/messages", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Hedwig-Fake-Scenario", "recipient_error")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}
