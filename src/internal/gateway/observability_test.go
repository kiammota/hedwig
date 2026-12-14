package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientCannotSpoofInternalServiceHeader(t *testing.T) {
	metrics := newRequestMetrics()
	handler := withObservability(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), metrics)
	req := httptest.NewRequest(http.MethodGet, "/codegen", nil)
	req.Header.Set("X-Codegen-Internal-Service", "forged-service")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	for key := range metrics.requests {
		if key.service == "forged-service" {
			t.Fatal("client-controlled internal service header affected metrics")
		}
		if key.service != "unknown" {
			t.Fatalf("unexpected service label %q", key.service)
		}
	}
}
