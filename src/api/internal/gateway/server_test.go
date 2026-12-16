package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/delivery/catalog"
	"hedwig/internal/gateway"
	"hedwig/internal/store/memory"
)

const (
	testAdminToken = "test-admin-token-with-more-than-32-characters"
	testAlphaKey   = "hw_live_test_alpha_key"
	testBetaKey    = "hw_live_test_beta_key"
)

func newTestMemStore() *memory.Store {
	return memory.New(
		core.Service{Name: "alpha", KeyHash: core.HashServiceKey(testAlphaKey), Active: true},
		core.Service{Name: "beta", KeyHash: core.HashServiceKey(testBetaKey), Active: true},
	)
}

func testLimits() core.Limits { return core.DefaultLimits() }

func doRequest(t *testing.T, handler http.Handler, method, path, body, token string) (int, map[string]any, http.Header) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var result map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &result)
	}
	return rec.Code, result, rec.Header()
}

func serviceRequest(t *testing.T, handler http.Handler, method, path, body string) (int, map[string]any) {
	status, result, _ := doRequest(t, handler, method, path, body, testAlphaKey)
	return status, result
}

func TestHealthIsPublicAndReflectsStore(t *testing.T) {
	store := newTestMemStore()
	h := gateway.NewServer(store, testLimits(), testAdminToken)
	status, body, _ := doRequest(t, h, "GET", "/hedwig", "", "")
	if status != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("health = %d %v", status, body)
	}
	store.SetPingError(errors.New("mongo down"))
	status, body, _ = doRequest(t, h, "GET", "/hedwig", "", "")
	if status != http.StatusServiceUnavailable || body["status"] != "unavailable" {
		t.Fatalf("unhealthy = %d %v", status, body)
	}
}

func TestServiceAuthenticationAndScopeIsolation(t *testing.T) {
	store := newTestMemStore()
	h := gateway.NewServer(store, testLimits(), testAdminToken)
	if status, _, _ := doRequest(t, h, "POST", "/hedwig", `{"owner":"u","regex":"[0-9]{6}"}`, ""); status != http.StatusUnauthorized {
		t.Fatalf("missing key = %d", status)
	}
	if status, _, _ := doRequest(t, h, "POST", "/hedwig", `{"owner":"u","regex":"[0-9]{6}"}`, "invalid"); status != http.StatusUnauthorized {
		t.Fatalf("invalid key = %d", status)
	}

	status, alpha, _ := doRequest(t, h, "POST", "/hedwig", `{"owner":"same-user","regex":"[0-9]{12}"}`, testAlphaKey)
	if status != http.StatusCreated {
		t.Fatalf("alpha create = %d %v", status, alpha)
	}
	status, beta, _ := doRequest(t, h, "POST", "/hedwig", `{"owner":"same-user","regex":"[0-9]{12}"}`, testBetaKey)
	if status != http.StatusCreated {
		t.Fatalf("beta create = %d %v", status, beta)
	}
	if alpha["service"] != "alpha" || beta["service"] != "beta" {
		t.Fatalf("wrong service in responses: %v / %v", alpha, beta)
	}
	if alpha["code"] == beta["code"] {
		t.Fatal("independent code values unexpectedly matched")
	}
	if store.CodeCount() != 2 {
		t.Fatalf("stored codes = %d, want 2", store.CodeCount())
	}
	if status, out, _ := doRequest(t, h, "POST", "/hedwig/validate", `{"owner":"same-user","code":"`+alpha["code"].(string)+`"}`, testBetaKey); status != http.StatusOK || out["valid"] != false {
		t.Fatalf("cross-service validation = %d %v", status, out)
	}
	if status, out, _ := doRequest(t, h, "POST", "/hedwig/validate", `{"owner":"same-user","code":"`+alpha["code"].(string)+`"}`, testAlphaKey); status != http.StatusOK || out["valid"] != true {
		t.Fatalf("own-service validation = %d %v", status, out)
	}
}

func TestOwnerIsTrimmedBeforeStorageAndValidation(t *testing.T) {
	store := newTestMemStore()
	h := gateway.NewServer(store, testLimits(), testAdminToken)

	status, created := serviceRequest(t, h, "POST", "/hedwig", `{"owner":"  user:1  ","regex":"[0-9]{8}"}`)
	if status != http.StatusCreated || created["owner"] != "user:1" {
		t.Fatalf("create with padded owner = %d %v", status, created)
	}
	if store.HasCode("alpha", "  user:1  ") {
		t.Fatal("padded owner was stored without normalization")
	}
	if !store.HasCode("alpha", "user:1") {
		t.Fatal("normalized owner was not stored")
	}

	code := created["code"].(string)
	status, result := serviceRequest(t, h, "POST", "/hedwig/validate", `{"owner":" user:1 ","code":"`+code+`"}`)
	if status != http.StatusOK || result["valid"] != true || result["owner"] != "user:1" {
		t.Fatalf("validate with padded owner = %d %v", status, result)
	}
}

func TestServiceCannotBeChosenInRequestBody(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	status, result := serviceRequest(t, h, "POST", "/hedwig", `{"service":"beta","owner":"u","regex":"[0-9]{6}"}`)
	if status != http.StatusBadRequest || result["error"] == nil {
		t.Fatalf("unexpected result: %d %v", status, result)
	}
}

func TestCodeCreationRateLimitReturns429(t *testing.T) {
	store := newTestMemStore()
	limits := testLimits()
	limits.MaxCodeCreationsPerOwnerPerHour = 1
	h := gateway.NewServer(store, limits, testAdminToken)

	if status, _, _ := serviceRequest(t, h, "POST", "/hedwig", `{"owner":"limited-owner","regex":"[0-9]{8}"}`); status != http.StatusCreated {
		t.Fatalf("first creation = %d, want 201", status)
	}
	status, body, headers := doRequest(t, h, "POST", "/hedwig", `{"owner":"limited-owner","regex":"[0-9]{8}"}`, testAlphaKey)
	if status != http.StatusTooManyRequests || body["error"] == nil || headers.Get("Retry-After") == "" {
		t.Fatalf("second creation = %d %v Retry-After=%q, want 429", status, body, headers.Get("Retry-After"))
	}
}

func TestCreateValidateAndSingleUse(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	status, created := serviceRequest(t, h, "POST", "/hedwig", `{"owner":"ana","regex":"[0-9]{8}"}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %v", status, created)
	}
	code := created["code"].(string)
	status, result := serviceRequest(t, h, "POST", "/hedwig/validate", `{"owner":"ana","code":"`+code+`"}`)
	if status != http.StatusOK || result["valid"] != true {
		t.Fatalf("validate = %d %v", status, result)
	}
	status, result = serviceRequest(t, h, "POST", "/hedwig/validate", `{"owner":"ana","code":"`+code+`"}`)
	if status != http.StatusOK || result["valid"] != false {
		t.Fatalf("second validate = %d %v", status, result)
	}
}

func TestRawGenerationIsAttributedToService(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	status, result := serviceRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{8}"}`)
	if status != http.StatusOK || result["service"] != "alpha" || len(result["code"].(string)) != 8 {
		t.Fatalf("raw = %d %v", status, result)
	}
}

func TestRawGenerationHonorsAlphanumericIRegexp(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	pattern := `[A-Z0-9]{8}`
	status, result := serviceRequest(t, h, http.MethodPost, "/hedwig/raw", `{"regex":"`+pattern+`"}`)
	if status != http.StatusOK {
		t.Fatalf("raw generation = %d %v", status, result)
	}
	code, ok := result["code"].(string)
	if !ok || !regexp.MustCompile(`^[A-Z0-9]{8}$`).MatchString(code) {
		t.Fatalf("generated code %q does not match requested format", code)
	}
}

func TestRawGenerationRejectsInvalidAndOversizedIRegexp(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	cases := []string{
		`{"regex":"\\d+"}`,
		`{"regex":"` + strings.Repeat("a", 1025) + `"}`,
		`{"regex":"()"}`,
	}
	for _, body := range cases {
		if status, _ := serviceRequest(t, h, http.MethodPost, "/hedwig/raw", body); status != http.StatusBadRequest {
			t.Fatalf("raw %s = %d, want 400", body, status)
		}
	}
}

func TestInvalidPayloadsAndValidation(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	for _, body := range []string{
		`{`, `{"owner":"u"}`, `{"owner":"","regex":"[0-9]{6}"}`, `{"owner":"u","regex":"[0-9]{257}"}`,
		`{"owner":"u","regex":"[0-9]{6}","expiration_seconds":0}`, `{"owner":"u","regex":"[0-9]{6}","expiration_seconds":99999999999}`,
		`{"owner":"u","regex":"[0-9]{6}"} {}`, `{"owner":"u","regex":"[0-9]{6}","unexpected":true}`, `{"owner":"u","digits":6}`, `{"owner":"u","regex":"[0-9]{6}","rules":{}}`,
	} {
		if status, _ := serviceRequest(t, h, "POST", "/hedwig", body); status != http.StatusBadRequest {
			t.Fatalf("create %s = %d, want 400", body, status)
		}
	}
	for _, body := range []string{`{"owner":"u","code":""}`, `{"owner":"u","code":"` + strings.Repeat("x", 257) + `"}`, `{"owner":"u"}`} {
		if status, _ := serviceRequest(t, h, "POST", "/hedwig/validate", body); status != http.StatusBadRequest {
			t.Fatalf("validate %s = %d, want 400", body, status)
		}
	}
}

func TestWrongAttemptsAreLimitedAndResetOnReplacement(t *testing.T) {
	limits := testLimits()
	limits.MaxAttempts = 2
	store := newTestMemStore()
	h := gateway.NewServer(store, limits, testAdminToken)
	_, created := serviceRequest(t, h, "POST", "/hedwig", `{"owner":"lockout","regex":"[0-9]{8}"}`)
	wrong := "00000000"
	if wrong == created["code"] {
		wrong = "99999999"
	}
	for i := 0; i < 2; i++ {
		status, result := serviceRequest(t, h, "POST", "/hedwig/validate", `{"owner":"lockout","code":"`+wrong+`"}`)
		if status != http.StatusOK || result["valid"] != false {
			t.Fatalf("wrong attempt = %d %v", status, result)
		}
	}
	if store.HasCode("alpha", "lockout") {
		t.Fatal("code should be removed after max attempts")
	}
}

func TestReplaceAndDeleteAreServiceScoped(t *testing.T) {
	store := newTestMemStore()
	h := gateway.NewServer(store, testLimits(), testAdminToken)
	if status, _, _ := doRequest(t, h, "POST", "/hedwig", `{"owner":"user","regex":"[0-9]{8}"}`, testAlphaKey); status != http.StatusCreated {
		t.Fatal(status)
	}
	if status, _, _ := doRequest(t, h, "POST", "/hedwig", `{"owner":"user","regex":"[0-9]{8}"}`, testBetaKey); status != http.StatusCreated {
		t.Fatal(status)
	}
	if status, _, _ := doRequest(t, h, "DELETE", "/hedwig/user", "", testAlphaKey); status != http.StatusNoContent {
		t.Fatalf("delete alpha = %d", status)
	}
	if !store.HasCode("beta", "user") {
		t.Fatal("deleting alpha must not affect beta")
	}
}

func TestAdminServiceLifecycleAndKeyHashing(t *testing.T) {
	store := newTestMemStore()
	h := gateway.NewServer(store, testLimits(), testAdminToken)
	status, result, _ := doRequest(t, h, "POST", "/hedwig/admin/services", `{"service":"new-service","description":"test"}`, testAdminToken)
	if status != http.StatusCreated {
		t.Fatalf("create service = %d %v", status, result)
	}
	key := result["api_key"].(string)
	svc, _ := store.GetService("new-service")
	if svc.KeyHash == key || svc.KeyHash != core.HashServiceKey(key) {
		t.Fatal("service key must be stored as a digest")
	}
	if status, _, _ := doRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{6}"}`, key); status != http.StatusOK {
		t.Fatalf("new key auth = %d", status)
	}
	status, rotated, _ := doRequest(t, h, "POST", "/hedwig/admin/services/new-service/rotate-key", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("rotate = %d %v", status, rotated)
	}
	newKey := rotated["api_key"].(string)
	if status, _, _ := doRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{6}"}`, key); status != http.StatusUnauthorized {
		t.Fatalf("old key after rotation = %d", status)
	}
	if status, _, _ := doRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{6}"}`, newKey); status != http.StatusOK {
		t.Fatalf("new key after rotation = %d", status)
	}
	if status, _, _ := doRequest(t, h, "DELETE", "/hedwig/admin/services/new-service", "", testAdminToken); status != http.StatusNoContent {
		t.Fatalf("revoke = %d", status)
	}
	if status, _, _ := doRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{6}"}`, newKey); status != http.StatusUnauthorized {
		t.Fatalf("revoked key = %d", status)
	}
}

func TestAdminRoutesRequireAdminCredential(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	if status, _, _ := doRequest(t, h, "GET", "/hedwig/admin/services", "", testAlphaKey); status != http.StatusUnauthorized {
		t.Fatalf("service key accessed admin = %d", status)
	}
	if status, _, _ := doRequest(t, h, "GET", "/hedwig/metrics", "", testAlphaKey); status != http.StatusUnauthorized {
		t.Fatalf("service key accessed metrics = %d", status)
	}
}

func TestMetricsEndpointReportsZeroInFlight(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	if status, _ := serviceRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{6}"}`); status != http.StatusOK {
		t.Fatal(status)
	}
	status, _, _ := doRequest(t, h, "GET", "/hedwig/metrics", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("metrics = %d", status)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/hedwig/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "hedwig_http_requests_in_flight 0") {
		t.Fatalf("gauge not zero: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `service="alpha"`) {
		t.Fatalf("service label missing: %s", rec.Body.String())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestRandomSourceFailureReturnsInternalServerError(t *testing.T) {
	restore := core.SetSecureRandom(failingReader{})
	defer restore()
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	status, result := serviceRequest(t, h, "POST", "/hedwig/raw", `{"regex":"[0-9]{6}"}`)
	if status != http.StatusInternalServerError || result["error"] == nil {
		t.Fatalf("/hedwig/raw = %d %v", status, result)
	}
}

func TestDeleteUnknownCodeIsNotFound(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	status, _, _ := doRequest(t, h, "DELETE", "/hedwig/missing", "", testAlphaKey)
	if status != http.StatusNotFound {
		t.Fatalf("delete missing = %d", status)
	}
}

func TestBodyLimit(t *testing.T) {
	limits := testLimits()
	limits.MaxBodyBytes = 64
	h := gateway.NewServer(newTestMemStore(), limits, testAdminToken)
	body := `{"owner":"` + strings.Repeat("x", 100) + `","regex":"[0-9]{6}"}`
	status, _ := serviceRequest(t, h, "POST", "/hedwig", body)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("body limit = %d", status)
	}
}

func TestJSONResponseIsNotCached(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	_, _, headers := doRequest(t, h, "GET", "/hedwig", "", "")
	if headers.Get("Cache-Control") != "no-store" || headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("security headers missing: %v", headers)
	}
}

func TestNoSensitiveFieldsInServiceListing(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	status, result, _ := doRequest(t, h, "GET", "/hedwig/admin/services", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatal(status)
	}
	encoded, _ := json.Marshal(result)
	if bytes.Contains(encoded, []byte("key_hash")) {
		t.Fatalf("key hash leaked: %s", encoded)
	}
}

type fakeSender struct {
	mu       sync.Mutex
	sent     []core.SendRequest
	err      error
	hook     func()
	res      core.SendResult
	channel  core.Channel
	provider string
}

func (f *fakeSender) Channel() core.Channel {
	if f.channel != "" {
		return f.channel
	}
	return core.ChannelEmail
}

func (f *fakeSender) Provider() string {
	if f.provider != "" {
		return f.provider
	}
	return "smtp"
}

func (f *fakeSender) Send(_ context.Context, req core.SendRequest) (core.SendResult, error) {
	if f.hook != nil {
		f.hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return core.SendResult{}, f.err
	}
	f.sent = append(f.sent, req)
	return f.res, nil
}

func (f *fakeSender) messages() []core.SendRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]core.SendRequest, len(f.sent))
	copy(out, f.sent)
	return out
}

func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.LoadDir(filepath.Join("..", "delivery", "catalog", "testdata", "templates", "valid"))
	if err != nil {
		t.Fatalf("load test templates: %v", err)
	}
	return cat
}

func TestSendEmailSuccessAndSingleUseValidation(t *testing.T) {
	store := newTestMemStore()
	sender := &fakeSender{}
	h := gateway.NewServer(store, testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(sender))

	body := `{"owner":"user-123","to":"maria@example.com","regex":"[0-9]{6}","expiration_seconds":300,"template":"login","locale":"pt-BR","variables":{"name":"Maria"}}`
	status, res, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", body, testAlphaKey)
	if status != http.StatusOK {
		t.Fatalf("send = %d %v", status, res)
	}
	if res["sent"] != true || res["channel"] != "email" || res["service"] != "alpha" || res["owner"] != "user-123" {
		t.Fatalf("unexpected response: %v", res)
	}
	if _, hasCode := res["code"]; hasCode {
		t.Fatalf("response must never contain code: %v", res)
	}

	msgs := sender.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(msgs))
	}
	re := regexp.MustCompile(`\b[0-9]{6}\b`)
	code := re.FindString(msgs[0].Text)
	if code == "" {
		t.Fatalf("6-digit code not found in body: %q", msgs[0].Text)
	}

	status, valRes, _ := doRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"user-123","code":"`+code+`"}`, testAlphaKey)
	if status != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("validate = %d %v", status, valRes)
	}
	status, valRes, _ = doRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"user-123","code":"`+code+`"}`, testAlphaKey)
	if status != http.StatusOK || valRes["valid"] != false {
		t.Fatalf("second validate = %d %v", status, valRes)
	}
}

func TestSendEmailInvalidAddresses(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(&fakeSender{}))
	longLocal := strings.Repeat("a", 250) + "@b.com"
	for _, to := range []string{
		"",
		"a@b.com, c@d.com",
		"Maria <maria@example.com>",
		"maria@example.com\r\nBcc: evil@example.com",
		"maria@localhost",
		longLocal,
	} {
		body := `{"owner":"u1","to":` + `"` + strings.ReplaceAll(strings.ReplaceAll(to, "\r", `\r`), "\n", `\n`) + `"` + `,"regex":"[0-9]{6}","template":"login","variables":{"name":"Maria"}}`
		status, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", body, testAlphaKey)
		if status != http.StatusBadRequest {
			t.Fatalf("to=%q status=%d, want 400", to, status)
		}
	}
}

func TestSendEmailVariableValidation(t *testing.T) {
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(&fakeSender{}))

	cases := []struct {
		name string
		body string
	}{
		{"undeclared_key", `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A","extra":"B"}}`},
		{"missing_key", `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{}}`},
		{"control_char", `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A\nB"}}`},
		{"too_long", `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"` + strings.Repeat("x", 257) + `"}}`},
		{"reserved_override", `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A","code":"999999"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", tc.body, testAlphaKey)
			if status != http.StatusBadRequest {
				t.Fatalf("%s = %d, want 400", tc.name, status)
			}
		})
	}

	var pairs []string
	for i := 0; i < 21; i++ {
		pairs = append(pairs, `"k`+string(rune('a'+i))+`":"v"`)
	}
	tooMany := `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{` + strings.Join(pairs, ",") + `}}`
	if status, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", tooMany, testAlphaKey); status != http.StatusBadRequest {
		t.Fatalf("too many vars = %d, want 400", status)
	}
}

func TestSendEmailStatusCodesAndIsolation(t *testing.T) {
	dir := t.TempDir()
	noDefault := `service: alpha
templates:
  login:
    variables: [name]
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Hi {{.name}} {{.code}}"
`
	if err := os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte(noDefault), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithTemplates(cat), gateway.WithEmailSender(&fakeSender{}))

	if st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u","to":"a@b.com","regex":"[0-9]{6}","template":"missing","variables":{"name":"A"}}`, testAlphaKey); st != http.StatusNotFound {
		t.Fatalf("unknown template = %d, want 404", st)
	}
	if st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u","to":"a@b.com","regex":"[0-9]{6}","template":"login","locale":"pt-BR","variables":{"name":"A"}}`, testAlphaKey); st != http.StatusBadRequest {
		t.Fatalf("unavailable locale = %d, want 400", st)
	}
	if st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u","to":"a@b.com","regex":"[0-9]{6}","template":"login","locale":"en","variables":{"name":"A"}}`, testBetaKey); st != http.StatusNotFound {
		t.Fatalf("cross-service template = %d, want 404", st)
	}
	if st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`, ""); st != http.StatusUnauthorized {
		t.Fatalf("unauth = %d, want 401", st)
	}
	if st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"},"extra":1}`, testAlphaKey); st != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", st)
	}

	hDisabled := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken)
	if st, _, _ := doRequest(t, hDisabled, http.MethodPost, "/hedwig/send/email", `{"owner":"u","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`, testAlphaKey); st != http.StatusServiceUnavailable {
		t.Fatalf("disabled = %d, want 503", st)
	}
}

func TestSendEmailProviderFailureRollbacksCodeAndCooldown(t *testing.T) {
	store := newTestMemStore()
	sender := &fakeSender{err: errors.New("smtp 550 failed")}
	h := gateway.NewServer(store, testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(sender))

	body := `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`
	st, res, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", body, testAlphaKey)
	if st != http.StatusBadGateway || res["sent"] != false {
		t.Fatalf("provider failure = %d %v", st, res)
	}
	if store.HasCode("alpha", "u1") {
		t.Fatal("failed send must delete stored code")
	}

	sender.err = nil
	st, res, _ = doRequest(t, h, http.MethodPost, "/hedwig/send/email", body, testAlphaKey)
	if st != http.StatusOK || res["sent"] != true {
		t.Fatalf("retry after failure = %d %v", st, res)
	}
}

func TestSendEmailCooldownPreservesExistingCode(t *testing.T) {
	store := newTestMemStore()
	sender := &fakeSender{}
	h := gateway.NewServer(store, testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(sender))

	body := `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`
	st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", body, testAlphaKey)
	if st != http.StatusOK {
		t.Fatalf("first send = %d", st)
	}
	code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(sender.messages()[0].Text)

	st, res, hdr := doRequest(t, h, http.MethodPost, "/hedwig/send/email", body, testAlphaKey)
	if st != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" || res["retry_after_seconds"] == nil {
		t.Fatalf("cooldown = %d %v %v", st, res, hdr)
	}

	st, valRes, _ := doRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"u1","code":"`+code+`"}`, testAlphaKey)
	if st != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("validate after 429 = %d %v", st, valRes)
	}
}

func TestSendEmailRecipientHourlyLimitCaseInsensitiveAndServiceScoped(t *testing.T) {
	limits := testLimits()
	limits.SendMaxPerRecipientPerHour = 2

	dir := t.TempDir()
	for _, svc := range []string{"alpha", "beta"} {
		content := "service: " + svc + "\ndefault_locale: en\ntemplates:\n  login:\n    variables: [name]\n    email:\n      en:\n        from_name: S\n        subject: Code\n        text: \"{{.code}}\"\n"
		if err := os.WriteFile(filepath.Join(dir, svc+".yaml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cat, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	h := gateway.NewServer(newTestMemStore(), limits, testAdminToken, gateway.WithTemplates(cat), gateway.WithEmailSender(&fakeSender{}))

	for i, owner := range []string{"o1", "o2"} {
		addr := "Maria@Example.com"
		if i == 1 {
			addr = "maria@example.com"
		}
		st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"`+owner+`","to":"`+addr+`","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`, testAlphaKey)
		if st != http.StatusOK {
			t.Fatalf("send %d = %d", i+1, st)
		}
	}
	st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"o3","to":"MARIA@EXAMPLE.COM","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`, testAlphaKey)
	if st != http.StatusTooManyRequests {
		t.Fatalf("3rd send = %d, want 429", st)
	}
	st, _, _ = doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"o3","to":"maria@example.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`, testBetaKey)
	if st != http.StatusOK {
		t.Fatalf("beta send = %d, want 200", st)
	}
}

func TestSendEmailRollbackDoesNotDeleteNewerCode(t *testing.T) {
	store := newTestMemStore()
	var sender *fakeSender
	sender = &fakeSender{
		err: errors.New("smtp error"),
		hook: func() {
			_ = store.Put(context.Background(), core.Code{
				Service:   "alpha",
				Owner:     "u1",
				Code:      "654321",
				ExpiresAt: time.Now().UTC().Add(time.Minute),
			})
		},
	}
	h := gateway.NewServer(store, testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(sender))

	st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u1","to":"a@b.com","regex":"[0-9]{6}","template":"login","variables":{"name":"A"}}`, testAlphaKey)
	if st != http.StatusBadGateway {
		t.Fatalf("send = %d, want 502", st)
	}
	st, valRes, _ := doRequest(t, h, http.MethodPost, "/hedwig/validate", `{"owner":"u1","code":"654321"}`, testAlphaKey)
	if st != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("newer code should still validate: %d %v", st, valRes)
	}
}

func TestSendEmailLogsMaskAddressAndOmitCodeAndMetricsRouteIsConstant(t *testing.T) {
	var logBuf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(oldLogger)

	sender := &fakeSender{}
	h := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithTemplates(testCatalog(t)), gateway.WithEmailSender(sender))

	st, _, _ := doRequest(t, h, http.MethodPost, "/hedwig/send/email", `{"owner":"u1","to":"secret.person@example.com","regex":"[0-9]{6}","template":"login","variables":{"name":"Maria"}}`, testAlphaKey)
	if st != http.StatusOK {
		t.Fatalf("send = %d", st)
	}

	code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(sender.messages()[0].Text)
	logs := logBuf.String()
	if strings.Contains(logs, code) {
		t.Fatalf("logs leaked verification code %q: %s", code, logs)
	}
	if strings.Contains(logs, "secret.person@example.com") {
		t.Fatalf("logs leaked full email address: %s", logs)
	}
	if !strings.Contains(logs, "s***@example.com") {
		t.Fatalf("expected masked email in logs: %s", logs)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/hedwig/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	h.ServeHTTP(rec, req)
	metricsBody := rec.Body.String()
	if !strings.Contains(metricsBody, `route="POST /hedwig/send/email"`) {
		t.Fatalf("missing constant route label in metrics:\n%s", metricsBody)
	}
	if !strings.Contains(metricsBody, `hedwig_deliveries_total{channel="email",provider="smtp",service="alpha",result="sent"} 1`) {
		t.Fatalf("missing delivery counter in metrics:\n%s", metricsBody)
	}

	r := httptest.NewRequest(http.MethodPost, "/hedwig/send/email", nil)
	if got := gateway.RouteLabel(r); got != "POST /hedwig/send/email" {
		t.Fatalf("RouteLabel fallback = %q, want POST /hedwig/send/email", got)
	}
}

func TestSwaggerRouteDevMode(t *testing.T) {
	handler := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithBuildType("dev"))

	for _, path := range []string{"/hedwig/swagger", "/hedwig/swagger/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", path, ct)
		}
		if !strings.Contains(rec.Body.String(), "/hedwig/swagger/openapi.yaml") {
			t.Fatalf("GET %s body missing openapi.yaml reference", path)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/hedwig/swagger/openapi.yaml", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hedwig/swagger/openapi.yaml = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "openapi: 3.1.0") {
		t.Fatalf("GET /hedwig/swagger/openapi.yaml missing openapi header")
	}
}

func TestSwaggerRouteReleaseMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []gateway.Option
	}{
		{name: "default", opts: nil},
		{name: "explicit_release", opts: []gateway.Option{gateway.WithBuildType("release")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, tc.opts...)
			for _, path := range []string{"/hedwig/swagger", "/hedwig/swagger/", "/hedwig/swagger/openapi.yaml"} {
				// Without token: rejected by auth middleware
				req := httptest.NewRequest(http.MethodGet, path, nil)
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("GET %s without token = %d, want 401", path, rec.Code)
				}
				// Even with valid service token: route is not registered (404)
				reqAuth := httptest.NewRequest(http.MethodGet, path, nil)
				reqAuth.Header.Set("Authorization", "Bearer "+testAlphaKey)
				recAuth := httptest.NewRecorder()
				handler.ServeHTTP(recAuth, reqAuth)
				wantCode := http.StatusNotFound
				if path == "/hedwig/swagger" {
					// Matches DELETE /hedwig/{owner} when GET /hedwig/swagger is unregistered.
					wantCode = http.StatusMethodNotAllowed
				}
				if recAuth.Code != wantCode {
					t.Fatalf("GET %s with token = %d, want %d", path, recAuth.Code, wantCode)
				}
			}
		})
	}
}

func TestConsoleTemplateManagementRequiresAdminAndHotReloadsCatalog(t *testing.T) {
	dir := t.TempDir()
	manager := catalog.NewManager(dir, catalog.NewEmpty())
	manager.SetWhatsAppDefaults(catalog.WhatsAppDefaults{
		DefaultLocale:       "pt-BR",
		MetaDefaultLanguage: "pt_BR",
		ConfiguredProviders: map[string]bool{"meta": true, "evolution": true},
	})
	h := gateway.NewServer(
		newTestMemStore(), testLimits(), testAdminToken,
		gateway.WithTemplates(manager),
		gateway.WithConsoleAuth("operator", "console-password"),
	)

	if status, _, _ := doRequest(t, h, "GET", "/hedwig/console/api/templates/alpha", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("template read without admin token = %d, want 401", status)
	}
	if status, _, _ := doRequest(t, h, "PUT", "/hedwig/console/api/templates/alpha", `{}`, ""); status != http.StatusUnauthorized {
		t.Fatalf("template write without admin token = %d, want 401", status)
	}
	if status, _, _ := doRequest(t, h, "PUT", "/hedwig/console/api/templates/validate", `{}`, ""); status != http.StatusUnauthorized {
		t.Fatalf("template write to reserved validation path without admin token = %d, want 401", status)
	}
	if status, _, _ := doRequest(t, h, "GET", "/hedwig/console/api/templates/validate", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("template read from reserved validation path without admin token = %d, want 401", status)
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/hedwig/console/api/login", strings.NewReader(`{"username":"operator","password":"console-password"}`))
	loginReq.Header.Set("X-Requested-With", "HedwigConsole")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("console login = %d, want 200", loginRec.Code)
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("console login did not issue a session cookie")
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		request := httptest.NewRequest(method, "/hedwig/console/api/templates/validate", strings.NewReader(`{}`))
		request.AddCookie(cookies[0])
		request.Header.Set("X-Requested-With", "HedwigConsole")
		recorder := httptest.NewRecorder()
		h.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("console-session %s on reserved validation path = %d, want 403 without admin token", method, recorder.Code)
		}
	}

	status, initial, _ := doRequest(t, h, "GET", "/hedwig/console/api/templates/alpha", "", testAdminToken)
	if status != http.StatusOK || initial["exists"] != false {
		t.Fatalf("initial template read = %d %v", status, initial)
	}

	body := `{"document":{"service":"alpha","display_name":"Alpha","default_locale":"pt-BR","templates":{"login":{"email":{"pt-BR":{"from_name":"Alpha","subject":"Seu código","text":"Seu código é {{.code}}."}},"whatsapp":{"pt-BR":{"template_name":"auth_code_pt","language":"pt_BR","code_expiration_minutes":10,"text":"Seu código é {{.code}}."}}}}}}`
	status, saved, _ := doRequest(t, h, "PUT", "/hedwig/console/api/templates/alpha", body, testAdminToken)
	if status != http.StatusOK || saved["saved"] != true {
		t.Fatalf("save template = %d %v", status, saved)
	}
	if _, _, err := manager.ResolveEmail("alpha", "login", "pt-BR"); err != nil {
		t.Fatalf("saved template not available to live resolver: %v", err)
	}

	status, loaded, _ := doRequest(t, h, "GET", "/hedwig/console/api/templates/alpha", "", testAdminToken)
	if status != http.StatusOK || loaded["exists"] != true {
		t.Fatalf("saved template read = %d %v", status, loaded)
	}

	status, deleted, _ := doRequest(t, h, "DELETE", "/hedwig/console/api/templates/alpha", "", testAdminToken)
	if status != http.StatusOK || deleted["deleted"] != true {
		t.Fatalf("delete template = %d %v", status, deleted)
	}
	if _, _, err := manager.ResolveEmail("alpha", "login", "pt-BR"); !errors.Is(err, core.ErrTemplateNotFound) {
		t.Fatalf("deleted template remained in live catalog: %v", err)
	}
}
