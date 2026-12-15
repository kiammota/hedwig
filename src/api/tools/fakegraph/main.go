package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type recordedMessage struct {
	ID           string `json:"id"`
	To           string `json:"to"`
	TemplateName string `json:"template_name"`
	Language     string `json:"language"`
	Code         string `json:"code"`
	Scenario     string `json:"scenario,omitempty"`
	CreatedAt    string `json:"created_at"`
}

type fakeGraphServer struct {
	accessToken string
	appSecret   string
	webhookURL  string
	httpClient  *http.Client

	mu       sync.Mutex
	messages []recordedMessage
	scenario string
	seq      atomic.Uint64
}

func newFakeGraphServer(accessToken, appSecret, webhookURL string) *fakeGraphServer {
	return &fakeGraphServer{
		accessToken: accessToken,
		appSecret:   appSecret,
		webhookURL:  webhookURL,
		httpClient:  &http.Client{Timeout: 5 * time.Second},
	}
}

func (f *fakeGraphServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /_fake/messages", f.handleListMessages)
	mux.HandleFunc("DELETE /_fake/messages", f.handleClearMessages)
	mux.HandleFunc("POST /_fake/scenario", f.handleSetScenario)
	mux.HandleFunc("POST /{version}/{phone_number_id}/messages", f.handleSendMessage)
	mux.HandleFunc("GET /{version}/{waba_id}/message_templates", f.handleListTemplates)
	return mux
}

func (f *fakeGraphServer) handleListMessages(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	out := append([]recordedMessage(nil), f.messages...)
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

func (f *fakeGraphServer) handleClearMessages(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	f.messages = nil
	f.scenario = ""
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeGraphServer) handleSetScenario(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scenario string `json:"scenario"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	f.mu.Lock()
	f.scenario = strings.TrimSpace(req.Scenario)
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"scenario": req.Scenario})
}

func (f *fakeGraphServer) activeScenario(r *http.Request) string {
	if h := strings.TrimSpace(r.Header.Get("X-Hedwig-Fake-Scenario")); h != "" {
		return h
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scenario
}

func (f *fakeGraphServer) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	if f.accessToken != "" {
		if r.Header.Get("Authorization") != "Bearer "+f.accessToken {
			writeGraphError(w, http.StatusUnauthorized, 190, "Invalid OAuth access token")
			return
		}
	}

	var payload struct {
		MessagingProduct string `json:"messaging_product"`
		To               string `json:"to"`
		Type             string `json:"type"`
		Template         struct {
			Name     string `json:"name"`
			Language struct {
				Code string `json:"code"`
			} `json:"language"`
			Components []struct {
				Type       string `json:"type"`
				SubType    string `json:"sub_type"`
				Index      string `json:"index"`
				Parameters []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"parameters"`
			} `json:"components"`
		} `json:"template"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&payload); err != nil {
		writeGraphError(w, http.StatusBadRequest, 100, "Invalid JSON payload")
		return
	}
	if payload.MessagingProduct != "whatsapp" || payload.Type != "template" || payload.Template.Name == "" || payload.Template.Language.Code == "" || payload.To == "" {
		writeGraphError(w, http.StatusBadRequest, 100, "Missing required template fields")
		return
	}

	var bodyCode, buttonCode string
	for _, c := range payload.Template.Components {
		if c.Type == "body" && len(c.Parameters) > 0 {
			bodyCode = c.Parameters[0].Text
		}
		if c.Type == "button" && c.SubType == "url" && len(c.Parameters) > 0 {
			buttonCode = c.Parameters[0].Text
		}
	}
	if bodyCode == "" || bodyCode != buttonCode {
		writeGraphError(w, http.StatusBadRequest, 132000, "Authentication template requires matching body and copy-code button parameters")
		return
	}

	scenario := f.activeScenario(r)
	switch scenario {
	case "recipient_error":
		writeGraphError(w, http.StatusBadRequest, 131026, "Message undeliverable")
		return
	case "throttled":
		w.Header().Set("Retry-After", "5")
		writeGraphError(w, http.StatusTooManyRequests, 130429, "Rate limit hit")
		return
	case "transient":
		writeGraphError(w, http.StatusInternalServerError, 131016, "Service temporarily unavailable")
		return
	case "timeout":
		time.Sleep(11 * time.Second)
		writeGraphError(w, http.StatusGatewayTimeout, 2, "Temporary timeout")
		return
	}

	msgID := fmt.Sprintf("wamid.fake.%d", f.seq.Add(1))
	f.mu.Lock()
	f.messages = append(f.messages, recordedMessage{
		ID:           msgID,
		To:           payload.To,
		TemplateName: payload.Template.Name,
		Language:     payload.Template.Language.Code,
		Code:         bodyCode,
		Scenario:     scenario,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	})
	f.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"messaging_product": "whatsapp",
		"contacts": []map[string]string{
			{"input": payload.To, "wa_id": strings.TrimPrefix(payload.To, "+")},
		},
		"messages": []map[string]string{
			{"id": msgID},
		},
	})

	if f.webhookURL != "" {
		go f.dispatchWebhooks(msgID, scenario)
	}
}

func (f *fakeGraphServer) dispatchWebhooks(msgID, scenario string) {
	sendStatus := func(status string, errCode int) {
		st := map[string]any{"id": msgID, "status": status}
		if errCode != 0 {
			st["errors"] = []map[string]int{{"code": errCode}}
		}
		f.postSignedWebhook(map[string]any{
			"object": "whatsapp_business_account",
			"entry": []map[string]any{
				{
					"changes": []map[string]any{
						{
							"field": "messages",
							"value": map[string]any{
								"statuses": []map[string]any{st},
							},
						},
					},
				},
			},
		})
	}

	time.Sleep(50 * time.Millisecond)
	switch scenario {
	case "webhook_failed":
		sendStatus("failed", 131026)
	case "webhook_reported":
		sendStatus("sent", 0)
		time.Sleep(30 * time.Millisecond)
		sendStatus("delivered", 0)
		time.Sleep(30 * time.Millisecond)
		f.postSignedWebhook(map[string]any{
			"object": "whatsapp_business_account",
			"entry": []map[string]any{
				{
					"changes": []map[string]any{
						{
							"field": "messages",
							"value": map[string]any{
								"messages": []map[string]any{
									{
										"type":    "button",
										"context": map[string]string{"id": msgID},
										"button":  map[string]string{"payload": "DID_NOT_REQUEST_CODE"},
									},
								},
							},
						},
					},
				},
			},
		})
	case "webhook_out_of_order":
		sendStatus("delivered", 0)
		time.Sleep(20 * time.Millisecond)
		sendStatus("delivered", 0)
		time.Sleep(20 * time.Millisecond)
		sendStatus("sent", 0)
	default:
		sendStatus("sent", 0)
		time.Sleep(30 * time.Millisecond)
		sendStatus("delivered", 0)
	}
}

func (f *fakeGraphServer) postSignedWebhook(payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, f.webhookURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if f.appSecret != "" {
		mac := hmac.New(sha256.New, []byte(f.appSecret))
		mac.Write(body)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		slog.Warn("fakegraph webhook delivery failed", "error", err)
		return
	}
	_ = resp.Body.Close()
}

func (f *fakeGraphServer) handleListTemplates(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"data": []map[string]any{
			{
				"name":                     "hedwig_auth_login",
				"language":                 "en_US",
				"status":                   "APPROVED",
				"category":                 "AUTHENTICATION",
				"message_send_ttl_seconds": 300,
				"components": []map[string]any{
					{
						"type": "BUTTONS",
						"buttons": []map[string]any{
							{"type": "OTP", "otp_type": "COPY_CODE"},
						},
					},
				},
			},
		},
	})
}

func writeGraphError(w http.ResponseWriter, status, code int, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    "OAuthException",
			"code":    code,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := strings.TrimSpace(os.Getenv("FAKEGRAPH_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8088"
	}
	srv := newFakeGraphServer(
		os.Getenv("FAKEGRAPH_ACCESS_TOKEN"),
		os.Getenv("FAKEGRAPH_APP_SECRET"),
		os.Getenv("FAKEGRAPH_WEBHOOK_URL"),
	)
	slog.Info("fakegraph listening", "addr", addr)
	if err := http.ListenAndServe(addr, srv.routes()); err != nil {
		slog.Error("fakegraph failed", "error", err)
		os.Exit(1)
	}
}
