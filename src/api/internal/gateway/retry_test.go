package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hedwig/internal/core"
)

func TestRetryAfterSecondsRoundsUpAndEnforcesMinimum(t *testing.T) {
	tests := []struct {
		name  string
		delay time.Duration
		want  int
	}{
		{name: "negative delay", delay: -time.Second, want: 1},
		{name: "zero delay", delay: 0, want: 1},
		{name: "fraction rounds up", delay: 1100 * time.Millisecond, want: 2},
		{name: "whole seconds stay unchanged", delay: 2 * time.Second, want: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := retryAfterSeconds(tt.delay); got != tt.want {
				t.Fatalf("retryAfterSeconds(%s) = %d, want %d", tt.delay, got, tt.want)
			}
		})
	}
}

func TestWriteServiceBusyReturnsRetryable503(t *testing.T) {
	recorder := httptest.NewRecorder()
	err := &core.ServiceBusyError{
		RetryAfter: 1100 * time.Millisecond,
		Message:    "code generation is temporarily busy; retry shortly",
	}

	if !writeServiceBusy(recorder, err) {
		t.Fatal("writeServiceBusy() = false, want true")
	}
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	if got := recorder.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After = %q, want %q", got, "2")
	}
	if !strings.Contains(recorder.Body.String(), `"retry_after_seconds":2`) {
		t.Fatalf("response body does not expose retry delay: %s", recorder.Body.String())
	}
}
