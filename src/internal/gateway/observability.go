package gateway

import (
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type metricKey struct {
	method  string
	route   string
	service string
	status  int
}

type deliveryMetricKey struct {
	channel string
	service string
	result  string
}

type deliveryStatusMetricKey struct {
	channel string
	status  string
}

type requestMetrics struct {
	mu             sync.Mutex
	requests       map[metricKey]uint64
	durations      map[metricKey]float64
	deliveries     map[deliveryMetricKey]uint64
	deliveryStatus map[deliveryStatusMetricKey]uint64
	waWebhook      map[string]uint64
	inFlight       atomic.Int64
}

func newRequestMetrics() *requestMetrics {
	return &requestMetrics{
		requests:       make(map[metricKey]uint64),
		durations:      make(map[metricKey]float64),
		deliveries:     make(map[deliveryMetricKey]uint64),
		deliveryStatus: make(map[deliveryStatusMetricKey]uint64),
		waWebhook:      make(map[string]uint64),
	}
}

func (m *requestMetrics) recordDelivery(channel, service, result string) {
	m.mu.Lock()
	m.deliveries[deliveryMetricKey{channel: channel, service: service, result: result}]++
	m.mu.Unlock()
}

func (m *requestMetrics) recordDeliveryStatus(channel, status string) {
	m.mu.Lock()
	m.deliveryStatus[deliveryStatusMetricKey{channel: channel, status: status}]++
	m.mu.Unlock()
}

func (m *requestMetrics) recordWhatsAppWebhookEvent(result string) {
	m.mu.Lock()
	m.waWebhook[result]++
	m.mu.Unlock()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status != 0 {
		return
	}
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(p)
}

// RouteLabel returns a low-cardinality route label for HTTP metrics and logs.
func RouteLabel(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	path := r.URL.Path
	switch {
	case path == "/codegen":
		return "GET /codegen"
	case path == "/codegen/raw":
		return "POST /codegen/raw"
	case path == "/codegen/validate":
		return "POST /codegen/validate"
	case path == "/codegen/send/email":
		return "POST /codegen/send/email"
	case path == "/codegen/send/whatsapp":
		return "POST /codegen/send/whatsapp"
	case strings.HasPrefix(path, "/codegen/deliveries/"):
		return "GET /codegen/deliveries/{delivery_id}"
	case strings.HasPrefix(path, "/codegen/"):
		return "DELETE /codegen/{owner}"
	case path == "/webhooks/whatsapp":
		return r.Method + " /webhooks/whatsapp"
	case path == "/admin/services":
		return r.Method + " /admin/services"
	case strings.Contains(path, "/rotate-key"):
		return "POST /admin/services/{service}/rotate-key"
	case strings.HasPrefix(path, "/admin/services/"):
		return "DELETE /admin/services/{service}"
	case path == "/metrics":
		return "GET /metrics"
	case path == "/" || strings.HasPrefix(path, "/assets/"):
		return "GET /console-assets"
	case strings.HasPrefix(path, "/console/api/deliveries/"):
		return "GET /console/api/deliveries/{delivery_id}"
	case strings.HasPrefix(path, "/console/api/"):
		return r.Method + " " + path
	default:
		return "unmatched"
	}
}

func withObservability(next http.Handler, metrics *requestMetrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This header is an internal middleware handoff, never trusted from clients.
		r.Header.Del("X-Codegen-Internal-Service")
		start := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		isScrape := r.Method == http.MethodGet && r.URL.Path == "/metrics"
		if !isScrape {
			metrics.inFlight.Add(1)
			defer metrics.inFlight.Add(-1)
		}
		rec := &statusRecorder{ResponseWriter: w}
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("http panic recovered", "panic", fmt.Sprint(recovered), "method", r.Method, "route", RouteLabel(r))
				if rec.status == 0 {
					writeError(rec, http.StatusInternalServerError, "internal server error")
				}
			}
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			route := RouteLabel(r)
			service := serviceFromContext(r.Context())
			if service == "" {
				service = r.Header.Get("X-Codegen-Internal-Service")
			}
			if service == "" {
				service = "unknown"
			}
			duration := time.Since(start)
			if !isScrape {
				key := metricKey{method: r.Method, route: route, service: service, status: status}
				metrics.mu.Lock()
				metrics.requests[key]++
				metrics.durations[key] += duration.Seconds()
				metrics.mu.Unlock()
			}
			slog.Info("http request", "method", r.Method, "route", route, "service", service, "status", status, "duration_ms", float64(duration.Microseconds())/1000)
		}()
		next.ServeHTTP(rec, r)
	})
}

func (m *requestMetrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	m.mu.Lock()
	keys := make([]metricKey, 0, len(m.requests))
	for key := range m.requests {
		keys = append(keys, key)
	}
	deliveryKeys := make([]deliveryMetricKey, 0, len(m.deliveries))
	for key := range m.deliveries {
		deliveryKeys = append(deliveryKeys, key)
	}
	statusKeys := make([]deliveryStatusMetricKey, 0, len(m.deliveryStatus))
	for key := range m.deliveryStatus {
		statusKeys = append(statusKeys, key)
	}
	whKeys := make([]string, 0, len(m.waWebhook))
	for key := range m.waWebhook {
		whKeys = append(whKeys, key)
	}
	m.mu.Unlock()

	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.route != b.route {
			return a.route < b.route
		}
		if a.service != b.service {
			return a.service < b.service
		}
		if a.method != b.method {
			return a.method < b.method
		}
		return a.status < b.status
	})
	sort.Slice(deliveryKeys, func(i, j int) bool {
		a, b := deliveryKeys[i], deliveryKeys[j]
		if a.channel != b.channel {
			return a.channel < b.channel
		}
		if a.service != b.service {
			return a.service < b.service
		}
		return a.result < b.result
	})
	sort.Slice(statusKeys, func(i, j int) bool {
		a, b := statusKeys[i], statusKeys[j]
		if a.channel != b.channel {
			return a.channel < b.channel
		}
		return a.status < b.status
	})
	sort.Strings(whKeys)

	_, _ = fmt.Fprintln(w, "# HELP codegen_http_requests_total Total HTTP requests handled.")
	_, _ = fmt.Fprintln(w, "# TYPE codegen_http_requests_total counter")
	_, _ = fmt.Fprintln(w, "# HELP codegen_http_request_duration_seconds_sum Cumulative HTTP request duration in seconds.")
	_, _ = fmt.Fprintln(w, "# TYPE codegen_http_request_duration_seconds_sum counter")
	_, _ = fmt.Fprintln(w, "# HELP codegen_http_request_duration_seconds_count Number of HTTP requests measured.")
	_, _ = fmt.Fprintln(w, "# TYPE codegen_http_request_duration_seconds_count counter")
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, key := range keys {
		labels := fmt.Sprintf(`method=%s,route=%s,service=%s,status=%s`, strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(key.service), strconv.Quote(strconv.Itoa(key.status)))
		_, _ = fmt.Fprintf(w, "codegen_http_requests_total{%s} %d\n", labels, m.requests[key])
		_, _ = fmt.Fprintf(w, "codegen_http_request_duration_seconds_sum{method=%s,route=%s,service=%s} %s\n", strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(key.service), strconv.FormatFloat(m.durations[key], 'f', 6, 64))
		_, _ = fmt.Fprintf(w, "codegen_http_request_duration_seconds_count{method=%s,route=%s,service=%s} %d\n", strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(key.service), m.requests[key])
	}
	_, _ = fmt.Fprintln(w, "# HELP codegen_deliveries_total Total code delivery attempts.")
	_, _ = fmt.Fprintln(w, "# TYPE codegen_deliveries_total counter")
	for _, key := range deliveryKeys {
		labels := fmt.Sprintf(`channel=%s,service=%s,result=%s`, strconv.Quote(key.channel), strconv.Quote(key.service), strconv.Quote(key.result))
		_, _ = fmt.Fprintf(w, "codegen_deliveries_total{%s} %d\n", labels, m.deliveries[key])
	}
	_, _ = fmt.Fprintln(w, "# HELP codegen_delivery_status_total Total delivery status transitions.")
	_, _ = fmt.Fprintln(w, "# TYPE codegen_delivery_status_total counter")
	for _, key := range statusKeys {
		labels := fmt.Sprintf(`channel=%s,status=%s`, strconv.Quote(key.channel), strconv.Quote(key.status))
		_, _ = fmt.Fprintf(w, "codegen_delivery_status_total{%s} %d\n", labels, m.deliveryStatus[key])
	}
	_, _ = fmt.Fprintln(w, "# HELP codegen_whatsapp_webhook_events_total Total WhatsApp webhook events processed.")
	_, _ = fmt.Fprintln(w, "# TYPE codegen_whatsapp_webhook_events_total counter")
	for _, res := range whKeys {
		_, _ = fmt.Fprintf(w, "codegen_whatsapp_webhook_events_total{result=%s} %d\n", strconv.Quote(res), m.waWebhook[res])
	}
	_, _ = fmt.Fprintf(w, "# HELP codegen_http_requests_in_flight Number of non-scrape requests currently being handled.\n# TYPE codegen_http_requests_in_flight gauge\ncodegen_http_requests_in_flight %d\n", m.inFlight.Load())
}
