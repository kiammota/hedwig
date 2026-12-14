package email_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"codegen/internal/core"
	"codegen/internal/delivery/catalog"
	"codegen/internal/delivery/email"
	"codegen/internal/gateway"
	"codegen/internal/store/memory"
)

type mailpitSummary struct {
	Messages []struct {
		ID      string `json:"ID"`
		Subject string `json:"Subject"`
		From    struct {
			Name    string `json:"Name"`
			Address string `json:"Address"`
		} `json:"From"`
		To []struct {
			Address string `json:"Address"`
		} `json:"To"`
	} `json:"messages"`
}

type mailpitMessage struct {
	ID      string `json:"ID"`
	Subject string `json:"Subject"`
	Text    string `json:"Text"`
	From    struct {
		Name    string `json:"Name"`
		Address string `json:"Address"`
	} `json:"From"`
	To []struct {
		Address string `json:"Address"`
	} `json:"To"`
}

func mailpitClient(t *testing.T) (smtpHost string, smtpPort int, apiBase string) {
	t.Helper()
	smtpAddr := os.Getenv("HEDWIG_TEST_SMTP_ADDR")
	if smtpAddr == "" {
		smtpAddr = os.Getenv("CODEGEN_TEST_SMTP_ADDR")
	}
	apiBase = os.Getenv("HEDWIG_TEST_MAILPIT_API")
	if apiBase == "" {
		apiBase = os.Getenv("CODEGEN_TEST_MAILPIT_API")
	}
	apiBase = strings.TrimRight(apiBase, "/")
	if smtpAddr == "" || apiBase == "" {
		t.Skip("HEDWIG_TEST_SMTP_ADDR and HEDWIG_TEST_MAILPIT_API are not configured")
	}
	host, portStr, ok := strings.Cut(smtpAddr, ":")
	if !ok {
		t.Fatalf("invalid SMTP addr %q", smtpAddr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("invalid SMTP port in %q: %v", smtpAddr, err)
	}
	return host, port, apiBase
}

func clearMailpit(t *testing.T, apiBase string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, apiBase+"/api/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/v1/messages = %d", resp.StatusCode)
	}
}

func TestSMTPIntegrationMailpit(t *testing.T) {
	host, port, apiBase := mailpitClient(t)
	clearMailpit(t, apiBase)

	sender, err := email.NewSMTSender(&email.Config{
		Host:        host,
		Port:        port,
		Security:    email.SecurityNone,
		FromAddress: "no-reply@hedwig.local",
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = sender.Send(context.Background(), core.SendRequest{
		To:       "maria@example.com",
		FromName: "Gavion",
		Subject:  "Seu código de acesso",
		Text:     "Olá Maria, seu código é 482910.",
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	resp, err := http.Get(apiBase + "/api/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list mailpitSummary
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(list.Messages))
	}
	msgID := list.Messages[0].ID

	detailResp, err := http.Get(apiBase + "/api/v1/message/" + msgID)
	if err != nil {
		t.Fatal(err)
	}
	defer detailResp.Body.Close()
	var detail mailpitMessage
	if err := json.NewDecoder(detailResp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if detail.From.Address != "no-reply@hedwig.local" || detail.From.Name != "Gavion" {
		t.Fatalf("unexpected From: %+v", detail.From)
	}
	if len(detail.To) != 1 || detail.To[0].Address != "maria@example.com" {
		t.Fatalf("unexpected To: %+v", detail.To)
	}
	if detail.Subject != "Seu código de acesso" {
		t.Fatalf("unexpected Subject: %q", detail.Subject)
	}
	if !strings.Contains(detail.Text, "Olá Maria, seu código é 482910.") {
		t.Fatalf("unexpected Text: %q", detail.Text)
	}

	hdrResp, err := http.Get(apiBase + "/api/v1/message/" + msgID + "/headers")
	if err != nil {
		t.Fatal(err)
	}
	defer hdrResp.Body.Close()
	var headers map[string][]string
	if err := json.NewDecoder(hdrResp.Body).Decode(&headers); err != nil {
		t.Fatal(err)
	}
	autoSub := headers["Auto-Submitted"]
	if len(autoSub) == 0 || autoSub[0] != "auto-generated" {
		t.Fatalf("missing Auto-Submitted header: %v", headers)
	}
}

func TestSMTPIntegrationClosedPortHonorsTimeout(t *testing.T) {
	sender, err := email.NewSMTSender(&email.Config{
		Host:        "127.0.0.1",
		Port:        19999,
		Security:    email.SecurityNone,
		FromAddress: "no-reply@hedwig.local",
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = sender.Send(context.Background(), core.SendRequest{
		To:      "maria@example.com",
		Subject: "Test",
		Text:    "Code 123456",
	})
	if err == nil {
		t.Fatal("expected error for closed port")
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("closed port took %v, expected <= 4s", elapsed)
	}
}

func TestSMTPIntegrationEndToEndHandlerAndValidate(t *testing.T) {
	host, port, apiBase := mailpitClient(t)
	clearMailpit(t, apiBase)

	sender, err := email.NewSMTSender(&email.Config{
		Host:        host,
		Port:        port,
		Security:    email.SecurityNone,
		FromAddress: "no-reply@hedwig.local",
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.LoadDir(filepath.Join("..", "catalog", "testdata", "templates", "valid"))
	if err != nil {
		t.Fatal(err)
	}
	const alphaKey = "cg_live_test_alpha_key"
	store := memory.New(core.Service{Name: "alpha", KeyHash: core.HashServiceKey(alphaKey), Active: true})
	h := gateway.NewServer(store, core.DefaultLimits(), "test-admin-token-with-more-than-32-characters",
		gateway.WithTemplates(cat),
		gateway.WithEmailSender(sender),
	)

	req, _ := http.NewRequest(http.MethodPost, "/codegen/send/email", strings.NewReader(`{"owner":"e2e-user","to":"e2e@example.com","digits":6,"template":"login","locale":"pt-BR","variables":{"name":"Maria"}}`))
	req.Header.Set("Authorization", "Bearer "+alphaKey)
	rec := newRecorder()
	h.ServeHTTP(rec, req)
	if rec.code != http.StatusOK {
		t.Fatalf("send = %d %s", rec.code, rec.body)
	}

	resp, err := http.Get(apiBase + "/api/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list mailpitSummary
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(list.Messages))
	}

	detailResp, err := http.Get(apiBase + "/api/v1/message/" + list.Messages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer detailResp.Body.Close()
	var detail mailpitMessage
	if err := json.NewDecoder(detailResp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(detail.Text)
	if code == "" {
		t.Fatalf("code not found in Mailpit message: %q", detail.Text)
	}

	valReq, _ := http.NewRequest(http.MethodPost, "/codegen/validate", strings.NewReader(`{"owner":"e2e-user","code":"`+code+`"}`))
	valReq.Header.Set("Authorization", "Bearer "+alphaKey)
	valRec := newRecorder()
	h.ServeHTTP(valRec, valReq)
	var valRes map[string]any
	_ = json.Unmarshal([]byte(valRec.body), &valRes)
	if valRec.code != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("validate = %d %v", valRec.code, valRes)
	}
}

type simpleRecorder struct {
	code   int
	header http.Header
	body   string
}

func newRecorder() *simpleRecorder {
	return &simpleRecorder{code: 200, header: make(http.Header)}
}

func (r *simpleRecorder) Header() http.Header         { return r.header }
func (r *simpleRecorder) WriteHeader(statusCode int)  { r.code = statusCode }
func (r *simpleRecorder) Write(p []byte) (int, error) { r.body += string(p); return len(p), nil }
