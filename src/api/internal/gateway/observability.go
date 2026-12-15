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

	"hedwig/internal/delivery/whatsapp/evolution"
)

type metricKey struct {
	method  string
	route   string
	service string
	status  int
}

type deliveryMetricKey struct {
	channel  string
	provider string
	service  string
	result   string
}

type deliveryStatusMetricKey struct {
	channel  string
	provider string
	status   string
}

type waWebhookMetricKey struct {
	provider string
	result   string
}

type requestMetrics struct {
	mu             sync.Mutex
	requests       map[metricKey]uint64
	durations      map[metricKey]float64
	deliveries     map[deliveryMetricKey]uint64
	deliveryStatus map[deliveryStatusMetricKey]uint64
	waWebhook      map[waWebhookMetricKey]uint64
	inFlight       atomic.Int64
	evoHealth      *evolution.HealthCache
	evoConnKnown   atomic.Bool
	evoConnUp      atomic.Int64
}

func newRequestMetrics() *requestMetrics {
	return &requestMetrics{
		requests:       make(map[metricKey]uint64),
		durations:      make(map[metricKey]float64),
		deliveries:     make(map[deliveryMetricKey]uint64),
		deliveryStatus: make(map[deliveryStatusMetricKey]uint64),
		waWebhook:      make(map[waWebhookMetricKey]uint64),
	}
}

func (m *requestMetrics) recordDelivery(channel, provider, service, result string) {
	m.mu.Lock()
	m.deliveries[deliveryMetricKey{channel: channel, provider: provider, service: service, result: result}]++
	m.mu.Unlock()
}

func (m *requestMetrics) recordDeliveryStatus(channel, provider, status string) {
	m.mu.Lock()
	m.deliveryStatus[deliveryStatusMetricKey{channel: channel, provider: provider, status: status}]++
	m.mu.Unlock()
}

func (m *requestMetrics) recordWhatsAppWebhookEvent(provider, result string) {
	m.mu.Lock()
	m.waWebhook[waWebhookMetricKey{provider: provider, result: result}]++
	m.mu.Unlock()
}

func (m *requestMetrics) setEvolutionConnectionUp(up bool) {
	m.evoConnKnown.Store(true)
	if up {
		m.evoConnUp.Store(1)
	} else {
		m.evoConnUp.Store(0)
	}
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
	case path == "/hedwig":
		return "GET /hedwig"
	case path == "/hedwig/raw":
		return "POST /hedwig/raw"
	case path == "/hedwig/validate":
		return "POST /hedwig/validate"
	case path == "/hedwig/send/email":
		return "POST /hedwig/send/email"
	case path == "/hedwig/send/whatsapp":
		return "POST /hedwig/send/whatsapp"
	case strings.HasPrefix(path, "/hedwig/deliveries/"):
		return "GET /hedwig/deliveries/{delivery_id}"
	case path == "/hedwig/webhooks/whatsapp":
		return r.Method + " /hedwig/webhooks/whatsapp"
	case path == "/hedwig/webhooks/evolution":
		return r.Method + " /hedwig/webhooks/evolution"
	case path == "/hedwig/admin/services":
		return r.Method + " /hedwig/admin/services"
	case strings.HasPrefix(path, "/hedwig/admin/services/") && strings.Contains(path, "/rotate-key"):
		return "POST /hedwig/admin/services/{service}/rotate-key"
	case strings.HasPrefix(path, "/hedwig/admin/services/"):
		return "DELETE /hedwig/admin/services/{service}"
	case path == "/hedwig/metrics":
		return "GET /hedwig/metrics"
	case path == "/hedwig/swagger" || path == "/hedwig/swagger/" || path == "/hedwig/swagger/openapi.yaml":
		return "GET /hedwig/swagger"
	case path == "/hedwig/console" || path == "/hedwig/console/" || strings.HasPrefix(path, "/hedwig/console/assets/"):
		return "GET /hedwig/console-assets"
	case strings.HasPrefix(path, "/hedwig/console/api/deliveries/"):
		return "GET /hedwig/console/api/deliveries/{delivery_id}"
	case strings.HasPrefix(path, "/hedwig/console/api/"):
		return r.Method + " " + path
	case strings.HasPrefix(path, "/hedwig/"):
		return "DELETE /hedwig/{owner}"
	default:
		return "unmatched"
	}
}

func withObservability(next http.Handler, metrics *requestMetrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This header is an internal middleware handoff, never trusted from clients.
		r.Header.Del("X-Hedwig-Internal-Service")
		start := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		isScrape := r.Method == http.MethodGet && r.URL.Path == "/hedwig/metrics"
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
				service = r.Header.Get("X-Hedwig-Internal-Service")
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
	whKeys := make([]waWebhookMetricKey, 0, len(m.waWebhook))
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
		if a.provider != b.provider {
			return a.provider < b.provider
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
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		return a.status < b.status
	})
	sort.Slice(whKeys, func(i, j int) bool {
		a, b := whKeys[i], whKeys[j]
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		return a.result < b.result
	})

	_, _ = fmt.Fprintln(w, "# HELP hedwig_http_requests_total Total HTTP requests handled.")
	_, _ = fmt.Fprintln(w, "# TYPE hedwig_http_requests_total counter")
	_, _ = fmt.Fprintln(w, "# HELP hedwig_http_request_duration_seconds_sum Cumulative HTTP request duration in seconds.")
	_, _ = fmt.Fprintln(w, "# TYPE hedwig_http_request_duration_seconds_sum counter")
	_, _ = fmt.Fprintln(w, "# HELP hedwig_http_request_duration_seconds_count Number of HTTP requests measured.")
	_, _ = fmt.Fprintln(w, "# TYPE hedwig_http_request_duration_seconds_count counter")
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, key := range keys {
		labels := fmt.Sprintf(`method=%s,route=%s,service=%s,status=%s`, strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(key.service), strconv.Quote(strconv.Itoa(key.status)))
		_, _ = fmt.Fprintf(w, "hedwig_http_requests_total{%s} %d\n", labels, m.requests[key])
		_, _ = fmt.Fprintf(w, "hedwig_http_request_duration_seconds_sum{method=%s,route=%s,service=%s} %s\n", strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(key.service), strconv.FormatFloat(m.durations[key], 'f', 6, 64))
		_, _ = fmt.Fprintf(w, "hedwig_http_request_duration_seconds_count{method=%s,route=%s,service=%s} %d\n", strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(key.service), m.requests[key])
	}
	_, _ = fmt.Fprintln(w, "# HELP hedwig_deliveries_total Total code delivery attempts.")
	_, _ = fmt.Fprintln(w, "# TYPE hedwig_deliveries_total counter")
	for _, key := range deliveryKeys {
		labels := fmt.Sprintf(`channel=%s,provider=%s,service=%s,result=%s`, strconv.Quote(key.channel), strconv.Quote(key.provider), strconv.Quote(key.service), strconv.Quote(key.result))
		_, _ = fmt.Fprintf(w, "hedwig_deliveries_total{%s} %d\n", labels, m.deliveries[key])
	}
	_, _ = fmt.Fprintln(w, "# HELP hedwig_delivery_status_total Total delivery status transitions.")
	_, _ = fmt.Fprintln(w, "# TYPE hedwig_delivery_status_total counter")
	for _, key := range statusKeys {
		labels := fmt.Sprintf(`channel=%s,provider=%s,status=%s`, strconv.Quote(key.channel), strconv.Quote(key.provider), strconv.Quote(key.status))
		_, _ = fmt.Fprintf(w, "hedwig_delivery_status_total{%s} %d\n", labels, m.deliveryStatus[key])
	}
	_, _ = fmt.Fprintln(w, "# HELP hedwig_whatsapp_webhook_events_total Total WhatsApp webhook events processed.")
	_, _ = fmt.Fprintln(w, "# TYPE hedwig_whatsapp_webhook_events_total counter")
	for _, key := range whKeys {
		labels := fmt.Sprintf(`provider=%s,result=%s`, strconv.Quote(key.provider), strconv.Quote(key.result))
		_, _ = fmt.Fprintf(w, "hedwig_whatsapp_webhook_events_total{%s} %d\n", labels, m.waWebhook[key])
	}
	if m.evoHealth != nil {
		snap := m.evoHealth.Snapshot()
		if snap.Known {
			val := 0
			if snap.Open {
				val = 1
			}
			_, _ = fmt.Fprintf(w, "# HELP hedwig_evolution_connection_up Whether the Evolution API WhatsApp connection is open (1) or down (0).\n# TYPE hedwig_evolution_connection_up gauge\nhedwig_evolution_connection_up %d\n", val)
		}
	} else if m.evoConnKnown.Load() {
		_, _ = fmt.Fprintf(w, "# HELP hedwig_evolution_connection_up Whether the Evolution API WhatsApp connection is open (1) or down (0).\n# TYPE hedwig_evolution_connection_up gauge\nhedwig_evolution_connection_up %d\n", m.evoConnUp.Load())
	}
	_, _ = fmt.Fprintf(w, "# HELP hedwig_http_requests_in_flight Number of non-scrape requests currently being handled.\n# TYPE hedwig_http_requests_in_flight gauge\nhedwig_http_requests_in_flight %d\n", m.inFlight.Load())
}
