package gateway_test

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"hedwig/internal/gateway"
)

func TestConsoleLogsAreAuthenticatedAndSanitized(t *testing.T) {
	buffer := gateway.NewConsoleLogBuffer(10)
	logger := slog.New(gateway.NewConsoleLogHandler(buffer, slog.NewTextHandler(io.Discard, nil)))
	logger.Info(
		"delivery sent",
		"service", "alpha",
		"provider", "smtp",
		"result", "sent",
		"status", http.StatusOK,
		"to", "private.person@example.com",
		"error", "sensitive connection detail",
	)

	handler := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithConsoleLogs(buffer))

	status, _, _ := doRequest(t, handler, http.MethodGet, "/hedwig/console/api/logs", "", "")
	if status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated logs request = %d, want 401", status)
	}

	status, result, _ := doRequest(t, handler, http.MethodGet, "/hedwig/console/api/logs?limit=10", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("logs request = %d, want 200", status)
	}
	items, ok := result["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("logs items = %#v, want one event", result["items"])
	}
	entry, ok := items[0].(map[string]any)
	if !ok || entry["message"] != "delivery sent" {
		t.Fatalf("log entry = %#v", items[0])
	}
	fields, ok := entry["fields"].(map[string]any)
	if !ok || fields["service"] != "alpha" || fields["result"] != "sent" {
		t.Fatalf("sanitized fields = %#v", entry["fields"])
	}
	encoded := strings.ToLower(strings.TrimSpace(result["items"].([]any)[0].(map[string]any)["message"].(string)))
	if strings.Contains(encoded, "private.person") || strings.Contains(encoded, "sensitive connection") {
		t.Fatalf("sensitive log content was exposed: %s", encoded)
	}
	if _, exists := fields["to"]; exists {
		t.Fatal("recipient field must not be exposed in console logs")
	}
	if _, exists := fields["error"]; exists {
		t.Fatal("error field must not be exposed in console logs")
	}
}

func TestConsoleLogBufferRetainsNewestEntriesAndFilters(t *testing.T) {
	buffer := gateway.NewConsoleLogBuffer(2)
	logger := slog.New(gateway.NewConsoleLogHandler(buffer, slog.NewTextHandler(io.Discard, nil)))
	logger.Info("first event", "service", "alpha")
	logger.Warn("second event", "service", "beta")
	logger.Error("third event", "service", "gamma")

	handler := gateway.NewServer(newTestMemStore(), testLimits(), testAdminToken, gateway.WithConsoleLogs(buffer))
	status, result, _ := doRequest(t, handler, http.MethodGet, "/hedwig/console/api/logs", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("logs request = %d", status)
	}
	items, ok := result["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("logs = %#v, want two retained events", result["items"])
	}
	newest := items[0].(map[string]any)
	older := items[1].(map[string]any)
	if newest["message"] != "third event" || older["message"] != "second event" {
		t.Fatalf("events are not newest-first: %#v", items)
	}
	if result["retained"] != float64(2) {
		t.Fatalf("retained = %#v, want 2", result["retained"])
	}

	status, filtered, _ := doRequest(t, handler, http.MethodGet, "/hedwig/console/api/logs?level=error", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("filtered logs request = %d", status)
	}
	filteredItems, ok := filtered["items"].([]any)
	if !ok || len(filteredItems) != 1 {
		t.Fatalf("filtered logs = %#v, want one error event", filtered["items"])
	}
	filteredEntry := filteredItems[0].(map[string]any)
	if filteredEntry["message"] != "third event" || filteredEntry["level"] != "error" {
		t.Fatalf("filtered event = %#v", filteredItems[0])
	}
}
