package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestFakeEvolutionSendAndWebhook(t *testing.T) {
	var mu sync.Mutex
	var gotEvents []map[string]any
	var gotSecret string

	wh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotSecret = r.Header.Get("X-Hedwig-Webhook-Secret")
		var ev map[string]any
		_ = json.NewDecoder(r.Body).Decode(&ev)
		gotEvents = append(gotEvents, ev)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer wh.Close()

	fake := newFakeEvolutionServer("inst-key-123", "hedwig-dev", wh.URL, "wh-sec-123")
	ts := httptest.NewServer(fake.routes())
	defer ts.Close()

	// Auth failure
	resp, err := http.Post(ts.URL+"/message/sendText/hedwig-dev", "application/json", bytes.NewBufferString(`{"number":"5511999999999","text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Valid sendText
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/message/sendText/hedwig-dev", bytes.NewBufferString(`{"number":"5511999999999","text":"Your code is 123456"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("apikey", "inst-key-123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}

	// Wait for async webhooks
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(gotEvents)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotEvents) < 2 {
		t.Fatalf("expected at least 2 webhook events, got %d", len(gotEvents))
	}
	if gotSecret != "wh-sec-123" {
		t.Fatalf("expected webhook secret header, got %q", gotSecret)
	}
}

func TestFakeEvolutionConnectionStateAndScenarios(t *testing.T) {
	fake := newFakeEvolutionServer("k", "hedwig-dev", "", "")
	ts := httptest.NewServer(fake.routes())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/instance/connectionState/hedwig-dev", nil)
	req.Header.Set("apikey", "k")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var out struct {
		Instance struct {
			State string `json:"state"`
		} `json:"instance"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Instance.State != "open" {
		t.Fatalf("expected open, got %q", out.Instance.State)
	}

	// Trigger not_on_whatsapp scenario
	sReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/message/sendText/hedwig-dev", bytes.NewBufferString(`{"number":"5511999999999","text":"hi"}`))
	sReq.Header.Set("apikey", "k")
	sReq.Header.Set("X-Hedwig-Fake-Scenario", "not_on_whatsapp")
	sResp, err := http.DefaultClient.Do(sReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", sResp.StatusCode)
	}
}
