package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/delivery/catalog"
	"hedwig/internal/gateway"
	"hedwig/internal/store/memory"
)

func newConsoleTestServer(t *testing.T, store *memory.Store) http.Handler {
	t.Helper()
	cat, err := catalog.LoadDir(filepath.Join("..", "delivery", "catalog", "testdata", "templates", "valid"))
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	return gateway.NewServer(
		store,
		testLimits(),
		testAdminToken,
		gateway.WithTemplates(cat),
		gateway.WithConsoleAuth("ops-admin", "super-secret-console-password"),
		gateway.WithConsoleDiagnostics(gateway.ConsoleDiagnostics{
			AppVersion:             "1.2.3",
			ConfigPath:             "/etc/hedwig/hedwig.toml",
			ConfigSource:           "file",
			TemplatesDir:           "/etc/hedwig/templates",
			TemplatesDirExists:     true,
			WhatsAppSendingEnabled: true,
			WhatsAppWebhooks:       true,
			WhatsAppPhoneNumberID:  "1234567890",
			WhatsAppWABAID:         "99887766",
			WhatsAppAPIVersion:     "v21.0",
			EmailEnabled:           true,
			SMTPHost:               "smtp.example.com",
			SMTPPort:               587,
			SMTPSecurity:           "starttls",
		}),
	)
}

func consoleLoginCookie(t *testing.T, h http.Handler, user, pass string) (*http.Cookie, int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	req := httptest.NewRequest("POST", "/hedwig/console/api/login", strings.NewReader(string(body)))
	req.RemoteAddr = "198.51.100.10:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	for _, c := range rec.Result().Cookies() {
		if c.Name == "hedwig_session" {
			return c, rec.Code, out
		}
	}
	return nil, rec.Code, out
}

func TestConsoleStaticUIServedPubliclyWithoutSecrets(t *testing.T) {
	h := newConsoleTestServer(t, newTestMemStore())

	req := httptest.NewRequest("GET", "/hedwig/console", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hedwig/console status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Hedwig Console") {
		t.Fatalf("GET /hedwig/console missing Hedwig Console title")
	}
	if strings.Contains(body, "super-secret-console-password") || strings.Contains(body, testAdminToken) {
		t.Fatalf("GET /hedwig/console leaked secret material")
	}

	reqJS := httptest.NewRequest("GET", "/hedwig/console/assets/app.js", nil)
	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, reqJS)
	if recJS.Code != http.StatusOK {
		t.Fatalf("GET /hedwig/console/assets/app.js status = %d", recJS.Code)
	}
}

func TestConsoleLoginDisabledReturns503(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	_, code, _ := consoleLoginCookie(t, h, "ops-admin", "anything")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured console login = %d, want 503", code)
	}
}

func TestConsoleAuthLifecycleCSRFAndRateLimit(t *testing.T) {
	store := newTestMemStore()
	h := newConsoleTestServer(t, store)

	// Unauthenticated protected console & admin routes return 401.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/hedwig/console/api/session"},
		{"GET", "/hedwig/console/api/overview"},
		{"GET", "/hedwig/console/api/templates"},
		{"GET", "/hedwig/console/api/deliveries"},
		{"GET", "/hedwig/console/api/settings"},
		{"GET", "/hedwig/admin/services"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// Service API key must NOT grant access to console or admin routes.
	reqSvc := httptest.NewRequest("GET", "/hedwig/console/api/overview", nil)
	reqSvc.Header.Set("Authorization", "Bearer "+testAlphaKey)
	recSvc := httptest.NewRecorder()
	h.ServeHTTP(recSvc, reqSvc)
	if recSvc.Code != http.StatusUnauthorized {
		t.Fatalf("service key on console route = %d, want 401", recSvc.Code)
	}

	// Wrong password fails with 401.
	_, badCode, _ := consoleLoginCookie(t, h, "ops-admin", "wrong-pass")
	if badCode != http.StatusUnauthorized {
		t.Fatalf("bad login = %d, want 401", badCode)
	}

	// Valid login issues HttpOnly SameSite=Lax cookie.
	cookie, okCode, loginBody := consoleLoginCookie(t, h, "ops-admin", "super-secret-console-password")
	if okCode != http.StatusOK || cookie == nil || loginBody["authenticated"] != true {
		t.Fatalf("valid login failed: code=%d cookie=%v body=%v", okCode, cookie, loginBody)
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected cookie attributes: %+v", cookie)
	}

	// Cookie grants GET /hedwig/console/api/session (with admin_authorized: false).
	reqSess := httptest.NewRequest("GET", "/hedwig/console/api/session", nil)
	reqSess.AddCookie(cookie)
	recSess := httptest.NewRecorder()
	h.ServeHTTP(recSess, reqSess)
	if recSess.Code != http.StatusOK || !strings.Contains(recSess.Body.String(), `"admin_authorized":false`) {
		t.Fatalf("GET /hedwig/console/api/session = %d body=%s", recSess.Code, recSess.Body.String())
	}

	// Cookie alone grants read-only overview, but admin routes/settings/metrics require HEDWIG_ADMIN_TOKEN (403).
	for _, tc := range []struct{ method, path string }{
		{"GET", "/hedwig/admin/services"},
		{"POST", "/hedwig/admin/services"},
		{"GET", "/hedwig/console/api/settings"},
		{"GET", "/hedwig/metrics"},
	} {
		reqDenied := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"service":"gamma"}`))
		reqDenied.AddCookie(cookie)
		if tc.method != "GET" {
			reqDenied.Header.Set("X-Requested-With", "HedwigConsole")
		}
		recDenied := httptest.NewRecorder()
		h.ServeHTTP(recDenied, reqDenied)
		if recDenied.Code != http.StatusForbidden {
			t.Fatalf("%s %s with cookie only = %d, want 403", tc.method, tc.path, recDenied.Code)
		}
	}

	// Cookie + wrong admin token returns 401 (never falls back silently to cookie).
	reqBadTok := httptest.NewRequest("GET", "/hedwig/admin/services", nil)
	reqBadTok.AddCookie(cookie)
	reqBadTok.Header.Set("Authorization", "Bearer wrong-admin-token")
	recBadTok := httptest.NewRecorder()
	h.ServeHTTP(recBadTok, reqBadTok)
	if recBadTok.Code != http.StatusUnauthorized {
		t.Fatalf("GET /hedwig/admin/services with bad admin token = %d, want 401", recBadTok.Code)
	}

	// Cookie + valid admin token grants full admin access.
	reqAdmin := httptest.NewRequest("GET", "/hedwig/admin/services", nil)
	reqAdmin.AddCookie(cookie)
	reqAdmin.Header.Set("Authorization", "Bearer "+testAdminToken)
	recAdmin := httptest.NewRecorder()
	h.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("GET /hedwig/admin/services with admin token = %d", recAdmin.Code)
	}

	// Cookie-authenticated mutation WITHOUT X-Requested-With: HedwigConsole is rejected with 403 (CSRF guard).
	reqNoCSRF := httptest.NewRequest("POST", "/hedwig/console/api/templates/validate", strings.NewReader(`{"service":"alpha","yaml":"x"}`))
	reqNoCSRF.AddCookie(cookie)
	recNoCSRF := httptest.NewRecorder()
	h.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("cookie POST without CSRF header = %d, want 403", recNoCSRF.Code)
	}

	// Admin-token mutation succeeds on /admin/services.
	reqCSRF := httptest.NewRequest("POST", "/hedwig/admin/services", strings.NewReader(`{"service":"gamma","description":"Gamma app"}`))
	reqCSRF.AddCookie(cookie)
	reqCSRF.Header.Set("Authorization", "Bearer "+testAdminToken)
	reqCSRF.Header.Set("X-Requested-With", "HedwigConsole")
	recCSRF := httptest.NewRecorder()
	h.ServeHTTP(recCSRF, reqCSRF)
	if recCSRF.Code != http.StatusCreated {
		t.Fatalf("admin POST /hedwig/admin/services = %d body=%s", recCSRF.Code, recCSRF.Body.String())
	}

	// Logout revokes the session cookie immediately.
	reqLogout := httptest.NewRequest("POST", "/hedwig/console/api/logout", nil)
	reqLogout.AddCookie(cookie)
	reqLogout.Header.Set("X-Requested-With", "HedwigConsole")
	recLogout := httptest.NewRecorder()
	h.ServeHTTP(recLogout, reqLogout)
	if recLogout.Code != http.StatusOK {
		t.Fatalf("logout = %d", recLogout.Code)
	}

	reqAfter := httptest.NewRequest("GET", "/hedwig/console/api/session", nil)
	reqAfter.AddCookie(cookie)
	recAfter := httptest.NewRecorder()
	h.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusUnauthorized {
		t.Fatalf("session after logout = %d, want 401", recAfter.Code)
	}

	// Repeated failed logins from same IP trigger 429 rate limiting.
	for i := 0; i < 12; i++ {
		_, code, _ := consoleLoginCookie(t, h, "ops-admin", "bad")
		if code == http.StatusTooManyRequests {
			return
		}
	}
	t.Fatal("expected 429 rate limit after repeated failed logins")
}

func TestConsoleOverviewTemplatesDeliveriesAndSettingsRedaction(t *testing.T) {
	store := newTestMemStore()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	if err := store.CreateDelivery(context.Background(), core.Delivery{
		ID:                "dl_11111111111111111111111111111111",
		Service:           "alpha",
		Owner:             "user-1",
		Channel:           core.ChannelWhatsApp,
		Template:          "login",
		Locale:            "pt-BR",
		RecipientMasked:   "+55******9999",
		RecipientHash:     "secret-hash",
		ProviderMessageID: "wamid.secret123",
		Status:            core.StatusFailed,
		CreatedAt:         now,
		UpdatedAt:         now,
		ExpiresAt:         now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	h := newConsoleTestServer(t, store)
	cookie, code, _ := consoleLoginCookie(t, h, "ops-admin", "super-secret-console-password")
	if code != http.StatusOK || cookie == nil {
		t.Fatalf("login failed: %d", code)
	}

	// Overview
	reqOv := httptest.NewRequest("GET", "/hedwig/console/api/overview", nil)
	reqOv.AddCookie(cookie)
	recOv := httptest.NewRecorder()
	h.ServeHTTP(recOv, reqOv)
	if recOv.Code != http.StatusOK {
		t.Fatalf("overview = %d %s", recOv.Code, recOv.Body.String())
	}
	if strings.Contains(recOv.Body.String(), "wamid.secret123") || strings.Contains(recOv.Body.String(), "secret-hash") {
		t.Fatalf("overview leaked provider id or hash: %s", recOv.Body.String())
	}

	// Templates & dry-run validation
	reqTmpl := httptest.NewRequest("GET", "/hedwig/console/api/templates", nil)
	reqTmpl.AddCookie(cookie)
	recTmpl := httptest.NewRecorder()
	h.ServeHTTP(recTmpl, reqTmpl)
	if recTmpl.Code != http.StatusOK || !strings.Contains(recTmpl.Body.String(), `"alpha"`) {
		t.Fatalf("templates = %d %s", recTmpl.Code, recTmpl.Body.String())
	}

	badYAML := `{"service":"alpha","yaml":"default_locale: en\ntemplates:\n  login:\n    email:\n      en:\n        subject: Hi\n        text: No code placeholder\n"}`
	reqVal := httptest.NewRequest("POST", "/hedwig/console/api/templates/validate", strings.NewReader(badYAML))
	reqVal.AddCookie(cookie)
	reqVal.Header.Set("X-Requested-With", "HedwigConsole")
	recVal := httptest.NewRecorder()
	h.ServeHTTP(recVal, reqVal)
	if recVal.Code != http.StatusOK || !strings.Contains(recVal.Body.String(), `"valid":false`) {
		t.Fatalf("validate bad YAML = %d %s", recVal.Code, recVal.Body.String())
	}

	// Deliveries list + single lookup with secret redaction
	reqDel := httptest.NewRequest("GET", "/hedwig/console/api/deliveries?channel=whatsapp&status=failed", nil)
	reqDel.AddCookie(cookie)
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK || !strings.Contains(recDel.Body.String(), "dl_11111111111111111111111111111111") {
		t.Fatalf("deliveries list = %d %s", recDel.Code, recDel.Body.String())
	}
	if strings.Contains(recDel.Body.String(), "wamid.secret123") || strings.Contains(recDel.Body.String(), "secret-hash") {
		t.Fatalf("deliveries list leaked sensitive fields")
	}

	reqOne := httptest.NewRequest("GET", "/hedwig/console/api/deliveries/dl_11111111111111111111111111111111", nil)
	reqOne.AddCookie(cookie)
	recOne := httptest.NewRecorder()
	h.ServeHTTP(recOne, reqOne)
	if recOne.Code != http.StatusOK || strings.Contains(recOne.Body.String(), "wamid.secret123") {
		t.Fatalf("delivery detail = %d %s", recOne.Code, recOne.Body.String())
	}

	// Settings requires admin token (403 with cookie only) and must not contain secrets
	reqSetDenied := httptest.NewRequest("GET", "/hedwig/console/api/settings", nil)
	reqSetDenied.AddCookie(cookie)
	recSetDenied := httptest.NewRecorder()
	h.ServeHTTP(recSetDenied, reqSetDenied)
	if recSetDenied.Code != http.StatusForbidden {
		t.Fatalf("settings with cookie only = %d, want 403", recSetDenied.Code)
	}

	reqSet := httptest.NewRequest("GET", "/hedwig/console/api/settings", nil)
	reqSet.AddCookie(cookie)
	reqSet.Header.Set("Authorization", "Bearer "+testAdminToken)
	recSet := httptest.NewRecorder()
	h.ServeHTTP(recSet, reqSet)
	if recSet.Code != http.StatusOK {
		t.Fatalf("settings = %d", recSet.Code)
	}
	if strings.Contains(recSet.Body.String(), "super-secret-console-password") || strings.Contains(recSet.Body.String(), testAdminToken) {
		t.Fatalf("settings leaked secrets")
	}
}
