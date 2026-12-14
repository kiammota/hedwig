package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearHedwigAndCodegenEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"MONGODB_URI",
		"HEDWIG_ADMIN_TOKEN", "CODEGEN_ADMIN_TOKEN",
		"HEDWIG_CONFIG", "CODEGEN_CONFIG",
		"HEDWIG_TEMPLATES_DIR", "CODEGEN_TEMPLATES_DIR",
		"HEDWIG_SMTP_HOST", "CODEGEN_SMTP_HOST",
		"HEDWIG_SMTP_PORT", "CODEGEN_SMTP_PORT",
		"HEDWIG_SMTP_SECURITY", "CODEGEN_SMTP_SECURITY",
		"HEDWIG_SMTP_USERNAME", "CODEGEN_SMTP_USERNAME",
		"HEDWIG_SMTP_PASSWORD", "CODEGEN_SMTP_PASSWORD",
		"HEDWIG_SMTP_FROM_ADDRESS", "CODEGEN_SMTP_FROM_ADDRESS",
		"HEDWIG_WHATSAPP_ACCESS_TOKEN",
		"HEDWIG_WHATSAPP_PHONE_NUMBER_ID",
		"HEDWIG_WHATSAPP_WABA_ID",
		"HEDWIG_WHATSAPP_APP_SECRET",
		"HEDWIG_WHATSAPP_WEBHOOK_VERIFY_TOKEN",
		"HEDWIG_WHATSAPP_API_BASE_URL",
		"HEDWIG_WHATSAPP_PROVIDER",
		"HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE",
		"HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE",
		"HEDWIG_EVOLUTION_URL",
		"HEDWIG_EVOLUTION_API_KEY",
		"HEDWIG_EVOLUTION_INSTANCE",
		"HEDWIG_EVOLUTION_WEBHOOK_SECRET",
	} {
		t.Setenv(key, "")
	}
}

func TestCheckValidDirectoryWithoutMongoOrAdminToken(t *testing.T) {
	clearHedwigAndCodegenEnv(t)

	cfgPath := filepath.Join(t.TempDir(), "missing-hedwig.toml")
	t.Setenv("HEDWIG_CONFIG", cfgPath)

	validDir := filepath.Join("internal", "delivery", "catalog", "testdata", "templates", "valid")
	report, err := runCheck([]string{"--templates", validDir})
	if err != nil {
		t.Fatalf("runCheck failed: %v\n%s", err, report)
	}
	if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
		t.Fatalf("check must not create %s", cfgPath)
	}
	if !strings.Contains(report, "1 services, 1 templates, 2 locales") {
		t.Fatalf("unexpected report:\n%s", report)
	}
}

func TestCheckBrokenDirectoryReportsOffendingFile(t *testing.T) {
	clearHedwigAndCodegenEnv(t)
	t.Setenv("HEDWIG_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))

	invalidDir := filepath.Join("internal", "delivery", "catalog", "testdata", "templates", "invalid_sms")
	report, err := runCheck([]string{"--templates", invalidDir})
	if err == nil {
		t.Fatalf("expected error for broken templates directory, got:\n%s", report)
	}
	if !strings.Contains(report, "alpha.yaml") {
		t.Fatalf("expected offending file in report:\n%s", report)
	}
}

func TestCheckInvalidSMTPConfigFails(t *testing.T) {
	clearHedwigAndCodegenEnv(t)
	t.Setenv("HEDWIG_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))
	t.Setenv("HEDWIG_SMTP_HOST", "smtp.example.com")
	t.Setenv("HEDWIG_SMTP_SECURITY", "none")
	t.Setenv("HEDWIG_SMTP_USERNAME", "user")
	t.Setenv("HEDWIG_SMTP_PASSWORD", "pass")
	t.Setenv("HEDWIG_SMTP_FROM_ADDRESS", "no-reply@example.com")

	_, err := runCheck(nil)
	if err == nil {
		t.Fatal("expected error when credentials are set with security=none")
	}
}

func TestCheckWhatsAppOnlineAgainstMockGraphAPI(t *testing.T) {
	clearHedwigAndCodegenEnv(t)
	t.Setenv("HEDWIG_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))

	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v27.0/waba-123/message_templates" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"name":                     "auth_login_en",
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
	}))
	defer graph.Close()

	t.Setenv("HEDWIG_WHATSAPP_ACCESS_TOKEN", "token-123")
	t.Setenv("HEDWIG_WHATSAPP_PHONE_NUMBER_ID", "pn-123")
	t.Setenv("HEDWIG_WHATSAPP_WABA_ID", "waba-123")
	t.Setenv("HEDWIG_WHATSAPP_API_BASE_URL", graph.URL)

	tmplDir := t.TempDir()
	yamlContent := `service: alpha
default_locale: en-US
templates:
  login:
    whatsapp:
      en-US:
        template_name: auth_login_en
        language: en_US
        code_expiration_minutes: 5
`
	if err := os.WriteFile(filepath.Join(tmplDir, "alpha.yaml"), []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write template: %v", err)
	}

	report, err := runCheck([]string{"--templates", tmplDir, "--online"})
	if err != nil {
		t.Fatalf("runCheck --online failed: %v\n%s", err, report)
	}
	if !strings.Contains(report, "whatsapp meta online: ok") || !strings.Contains(report, "ttl=300s") {
		t.Fatalf("unexpected online report:\n%s", report)
	}
}

func TestRunCheckEvolutionOnline(t *testing.T) {
	clearHedwigAndCodegenEnv(t)
	state := "open"
	evo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/instance/connectionState/hedwig-dev" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"instance":{"instanceName":"hedwig-dev","state":"` + state + `"}}`))
	}))
	defer evo.Close()

	t.Setenv("HEDWIG_CONFIG", filepath.Join(t.TempDir(), "hedwig.toml"))
	t.Setenv("HEDWIG_TEMPLATES_DIR", t.TempDir())
	t.Setenv("HEDWIG_EVOLUTION_URL", evo.URL)
	t.Setenv("HEDWIG_EVOLUTION_API_KEY", "evo-secret-key")
	t.Setenv("HEDWIG_EVOLUTION_INSTANCE", "hedwig-dev")

	report, err := runCheck([]string{"--online"})
	if err != nil {
		t.Fatalf("runCheck Evolution --online failed: %v\n%s", err, report)
	}
	if !strings.Contains(report, "whatsapp: provider=evolution (source=auto)") ||
		!strings.Contains(report, "unofficial connection") ||
		!strings.Contains(report, "whatsapp evolution online: ok (state=open)") {
		t.Fatalf("unexpected report:\n%s", report)
	}
	if strings.Contains(report, "evo-secret-key") || strings.Contains(report, "hedwig-dev") {
		t.Fatalf("report leaked secret or instance name:\n%s", report)
	}

	state = "close"
	if _, err := runCheck([]string{"--online"}); err == nil {
		t.Fatal("expected error when Evolution connection state is close")
	}
}
