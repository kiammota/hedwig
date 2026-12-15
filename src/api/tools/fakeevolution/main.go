package main

import (
	"bytes"
	"encoding/json"
	"errors"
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
	ID        string `json:"id"`
	Instance  string `json:"instance"`
	Number    string `json:"number"`
	Text      string `json:"text"`
	Delay     int    `json:"delay,omitempty"`
	Scenario  string `json:"scenario,omitempty"`
	CreatedAt string `json:"created_at"`
}

type fakeEvolutionServer struct {
	apiKey        string
	instance      string
	webhookURL    string
	webhookSecret string
	httpClient    *http.Client

	mu              sync.Mutex
	messages        []recordedMessage
	scenario        string
	connectionState string
	seq             atomic.Uint64
}

func newFakeEvolutionServer(apiKey, instance, webhookURL, webhookSecret string) *fakeEvolutionServer {
	if instance == "" {
		instance = "hedwig-dev"
	}
	return &fakeEvolutionServer{
		apiKey:          apiKey,
		instance:        instance,
		webhookURL:      webhookURL,
		webhookSecret:   webhookSecret,
		httpClient:      &http.Client{Timeout: 5 * time.Second},
		connectionState: "open",
	}
}

func (f *fakeEvolutionServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /_fake/messages", f.handleListMessages)
	mux.HandleFunc("DELETE /_fake/messages", f.handleClearMessages)
	mux.HandleFunc("POST /_fake/scenario", f.handleSetScenario)
	mux.HandleFunc("GET /instance/connectionState/{instance}", f.handleConnectionState)
	mux.HandleFunc("POST /message/sendText/{instance}", f.handleSendText)
	return mux
}

func (f *fakeEvolutionServer) handleListMessages(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	out := append([]recordedMessage(nil), f.messages...)
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

func (f *fakeEvolutionServer) handleClearMessages(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	f.messages = nil
	f.scenario = ""
	f.connectionState = "open"
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeEvolutionServer) handleSetScenario(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scenario        string `json:"scenario"`
		ConnectionState string `json:"connection_state"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	f.mu.Lock()
	if req.Scenario != "" || req.ConnectionState == "" {
		f.scenario = strings.TrimSpace(req.Scenario)
	}
	if req.ConnectionState != "" {
		f.connectionState = strings.ToLower(strings.TrimSpace(req.ConnectionState))
	}
	curScenario := f.scenario
	curState := f.connectionState
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"scenario": curScenario, "connection_state": curState})
}

func (f *fakeEvolutionServer) activeScenario(r *http.Request) string {
	if h := strings.TrimSpace(r.Header.Get("X-Hedwig-Fake-Scenario")); h != "" {
		return h
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scenario
}

func (f *fakeEvolutionServer) checkAuthAndInstance(w http.ResponseWriter, r *http.Request) (string, bool) {
	if f.apiKey != "" && r.Header.Get("apikey") != f.apiKey {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"status": 401, "error": "Unauthorized"})
		return "", false
	}
	inst := r.PathValue("instance")
	if f.instance != "" && inst != f.instance {
		writeJSON(w, http.StatusNotFound, map[string]any{"status": 404, "error": "Not Found", "message": "instance not found"})
		return "", false
	}
	return inst, true
}

func (f *fakeEvolutionServer) handleConnectionState(w http.ResponseWriter, r *http.Request) {
	inst, ok := f.checkAuthAndInstance(w, r)
	if !ok {
		return
	}
	f.mu.Lock()
	state := f.connectionState
	f.mu.Unlock()
	if state == "" {
		state = "open"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance": map[string]string{
			"instanceName": inst,
			"state":        state,
		},
	})
}

func (f *fakeEvolutionServer) handleSendText(w http.ResponseWriter, r *http.Request) {
	inst, ok := f.checkAuthAndInstance(w, r)
	if !ok {
		return
	}

	var payload struct {
		Number string `json:"number"`
		Text   string `json:"text"`
		Delay  int    `json:"delay"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": 400, "error": "Bad Request"})
		return
	}
	if strings.TrimSpace(payload.Number) == "" || strings.TrimSpace(payload.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": 400, "error": "Bad Request", "message": "number and text are required"})
		return
	}

	scenario := f.activeScenario(r)
	switch scenario {
	case "auth_fail":
		writeJSON(w, http.StatusUnauthorized, map[string]any{"status": 401, "error": "Unauthorized"})
		return
	case "not_on_whatsapp":
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"status": 400,
			"error":  "Bad Request",
			"response": map[string]any{
				"message": []map[string]any{
					{"exists": false, "jid": "", "number": payload.Number},
				},
			},
		})
		return
	case "connection_closed":
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": 503, "error": "Service Unavailable", "message": "instance not connected"})
		return
	case "rate_limit":
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"status": 429, "error": "Too Many Requests"})
		return
	case "server_error":
		writeJSON(w, http.StatusInternalServerError, map[string]any{"status": 500, "error": "Internal Server Error"})
		return
	}

	msgID := fmt.Sprintf("3EB0FAKEEVO%06d", f.seq.Add(1))
	f.mu.Lock()
	f.messages = append(f.messages, recordedMessage{
		ID:        msgID,
		Instance:  inst,
		Number:    payload.Number,
		Text:      payload.Text,
		Delay:     payload.Delay,
		Scenario:  scenario,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	f.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]any{
		"key": map[string]any{
			"remoteJid": payload.Number + "@s.whatsapp.net",
			"fromMe":    true,
			"id":        msgID,
		},
		"status": "PENDING",
	})

	if f.webhookURL != "" && scenario != "no_webhook" {
		go f.emitStatusSequence(inst, msgID)
	}
}

func (f *fakeEvolutionServer) emitStatusSequence(instance, msgID string) {
	statuses := []string{"SERVER_ACK", "DELIVERY_ACK"}
	for i, st := range statuses {
		time.Sleep(time.Duration(100*(i+1)) * time.Millisecond)
		f.postWebhook(map[string]any{
			"event":    "messages.update",
			"instance": instance,
			"apikey":   f.apiKey,
			"data": map[string]any{
				"keyId":  msgID,
				"status": st,
			},
		})
	}
}

func (f *fakeEvolutionServer) postWebhook(payload map[string]any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, f.webhookURL, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if f.webhookSecret != "" {
		req.Header.Set("X-Hedwig-Webhook-Secret", f.webhookSecret)
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		slog.Warn("fakeevolution webhook delivery failed", "error", err)
		return
	}
	_ = resp.Body.Close()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := strings.TrimSpace(os.Getenv("FAKEEVOLUTION_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8089"
	}
	srv := newFakeEvolutionServer(
		os.Getenv("FAKEEVOLUTION_API_KEY"),
		os.Getenv("FAKEEVOLUTION_INSTANCE"),
		os.Getenv("FAKEEVOLUTION_WEBHOOK_URL"),
		os.Getenv("FAKEEVOLUTION_WEBHOOK_SECRET"),
	)
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	slog.Info("fakeevolution listening", "addr", addr)
	if err := httpSrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		slog.Error("fakeevolution stopped", "error", err)
		os.Exit(1)
	}
}
