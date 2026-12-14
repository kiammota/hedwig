package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunTestSendEvolution(t *testing.T) {
	clearHedwigAndCodegenEnv(t)

	var gotBody map[string]any
	evo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/message/sendText/hedwig-dev" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"key":{"id":"3EB0TEST1"},"status":"PENDING"}`))
	}))
	defer evo.Close()

	t.Setenv("HEDWIG_EVOLUTION_URL", evo.URL)
	t.Setenv("HEDWIG_EVOLUTION_API_KEY", "evo-secret-key")
	t.Setenv("HEDWIG_EVOLUTION_INSTANCE", "hedwig-dev")

	// Declined interactive confirmation aborts without sending.
	var out bytes.Buffer
	if err := runTestSend([]string{"--to", "+5511999990001"}, strings.NewReader("n\n"), &out); err != nil {
		t.Fatalf("abort runTestSend: %v", err)
	}
	if gotBody != nil {
		t.Fatal("expected no HTTP call when user aborted")
	}
	if !strings.Contains(out.String(), "unofficial connection") || !strings.Contains(out.String(), "Aborted.") {
		t.Fatalf("unexpected output: %s", out.String())
	}

	// --yes sends fixed code 000000.
	out.Reset()
	if err := runTestSend([]string{"--to", "+5511999990001", "--yes"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runTestSend --yes: %v", err)
	}
	if gotBody == nil || gotBody["number"] != "5511999990001" || !strings.Contains(gotBody["text"].(string), "000000") {
		t.Fatalf("unexpected send payload: %+v", gotBody)
	}
	if !strings.Contains(out.String(), "Test message accepted via evolution") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestRunTestSendMeta(t *testing.T) {
	clearHedwigAndCodegenEnv(t)

	var sent bool
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = true
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.test.meta"}]}`))
	}))
	defer graph.Close()

	t.Setenv("HEDWIG_WHATSAPP_ACCESS_TOKEN", "tok")
	t.Setenv("HEDWIG_WHATSAPP_PHONE_NUMBER_ID", "pn-1")
	t.Setenv("HEDWIG_WHATSAPP_API_BASE_URL", graph.URL)

	// Missing HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE returns helpful error.
	var out bytes.Buffer
	if err := runTestSend([]string{"--to", "+5511999990001", "--provider", "meta", "--yes"}, strings.NewReader(""), &out); err == nil {
		t.Fatal("expected error when HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE is unset")
	}

	t.Setenv("HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE", "auth_default")
	t.Setenv("HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE", "en_US")
	if err := runTestSend([]string{"--to", "+5511999990001", "--provider", "meta", "--yes"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runTestSend meta: %v", err)
	}
	if !sent || !strings.Contains(out.String(), "Test message accepted via meta") {
		t.Fatalf("unexpected meta output: sent=%t out=%s", sent, out.String())
	}
}
