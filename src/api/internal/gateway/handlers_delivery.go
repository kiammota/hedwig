package gateway

import (
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"hedwig/internal/core"
)

func retryAfterSeconds(delay time.Duration) int {
	seconds := int(math.Ceil(delay.Seconds()))
	if seconds < 1 {
		return 1
	}
	return seconds
}

func (s *server) sendEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner             string            `json:"owner"`
		To                string            `json:"to"`
		Regex             string            `json:"regex"`
		ExpirationSeconds *int              `json:"expiration_seconds,omitempty"`
		Template          string            `json:"template"`
		Locale            string            `json:"locale,omitempty"`
		Variables         map[string]string `json:"variables"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	start := time.Now()
	service := serviceFromContext(r.Context())
	out, err := s.deliveries.SendEmail(r.Context(), core.SendEmailInput{
		Service:           service,
		Owner:             req.Owner,
		To:                req.To,
		Regex:             req.Regex,
		ExpirationSeconds: req.ExpirationSeconds,
		Template:          req.Template,
		Locale:            req.Locale,
		Variables:         req.Variables,
	})
	if err != nil {
		s.handleEmailError(w, out, err, start)
		return
	}
	s.metrics.recordDelivery("email", "smtp", out.Service, "sent")
	slog.Info("email delivery", "service", out.Service, "template", out.Template, "locale", out.Locale, "to", out.MaskedTo, "result", "sent", "duration_ms", float64(time.Since(start).Microseconds())/1000)
	writeJSON(w, http.StatusOK, map[string]any{
		"service":    out.Service,
		"owner":      out.Owner,
		"channel":    "email",
		"sent":       true,
		"expires_at": out.ExpiresAt,
	})
}

func (s *server) handleEmailError(w http.ResponseWriter, out core.SendEmailOutput, err error, start time.Time) {
	if errors.Is(err, core.ErrNotConfigured) {
		writeError(w, http.StatusServiceUnavailable, "email delivery not configured")
		return
	}
	var valErr *core.ValidationError
	if errors.As(err, &valErr) {
		writeError(w, http.StatusBadRequest, valErr.Message)
		return
	}
	if errors.Is(err, core.ErrTemplateNotFound) {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	if errors.Is(err, core.ErrLocaleNotAvailable) {
		writeError(w, http.StatusBadRequest, "locale not available")
		return
	}
	var rlErr *core.RateLimitedError
	if errors.As(err, &rlErr) {
		retrySec := retryAfterSeconds(rlErr.RetryAfter)
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		s.metrics.recordDelivery("email", "smtp", out.Service, "limited")
		slog.Info("email delivery", "service", out.Service, "template", out.Template, "locale", out.Locale, "to", out.MaskedTo, "result", "limited", "duration_ms", float64(time.Since(start).Microseconds())/1000)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": rlErr.Message, "retry_after_seconds": retrySec})
		return
	}
	if errors.Is(err, core.ErrGenerationBusy) {
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if errors.Is(err, core.ErrStorageUnavailable) {
		slog.Error("email delivery storage failure", "service", out.Service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	s.metrics.recordDelivery("email", "smtp", out.Service, "failed")
	slog.Error("email delivery failed", "service", out.Service, "template", out.Template, "locale", out.Locale, "to", out.MaskedTo, "result", "failed", "duration_ms", float64(time.Since(start).Microseconds())/1000, "error", err)
	writeJSON(w, http.StatusBadGateway, map[string]any{
		"service": out.Service,
		"owner":   out.Owner,
		"channel": "email",
		"sent":    false,
		"error":   "email delivery failed",
	})
}

func (s *server) sendWhatsApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner             string `json:"owner"`
		To                string `json:"to"`
		Regex             string `json:"regex"`
		ExpirationSeconds *int   `json:"expiration_seconds,omitempty"`
		Template          string `json:"template"`
		Locale            string `json:"locale,omitempty"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	start := time.Now()
	service := serviceFromContext(r.Context())
	out, err := s.deliveries.SendWhatsApp(r.Context(), core.SendWhatsAppInput{
		Service:           service,
		Owner:             req.Owner,
		To:                req.To,
		Regex:             req.Regex,
		ExpirationSeconds: req.ExpirationSeconds,
		Template:          req.Template,
		Locale:            req.Locale,
		ScenarioHint:      r.Header.Get("X-Hedwig-Fake-Scenario"),
	})
	if err != nil {
		s.handleWhatsAppError(w, out, err, start)
		return
	}
	provider := out.Provider
	if provider == "" {
		provider = "unknown"
	}
	s.metrics.recordDelivery("whatsapp", provider, out.Service, "accepted")
	s.metrics.recordDeliveryStatus("whatsapp", provider, string(core.StatusAccepted))
	slog.Info("whatsapp delivery",
		"service", out.Service,
		"template", out.Template,
		"locale", out.Locale,
		"channel", "whatsapp",
		"provider", provider,
		"delivery_id", out.DeliveryID,
		"to", out.MaskedTo,
		"result", "accepted",
		"duration_ms", float64(time.Since(start).Microseconds())/1000,
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"service":     out.Service,
		"owner":       out.Owner,
		"channel":     "whatsapp",
		"provider":    provider,
		"delivery_id": out.DeliveryID,
		"sent":        true,
		"status":      out.Status,
		"expires_at":  out.ExpiresAt,
	})
}

func (s *server) handleWhatsAppError(w http.ResponseWriter, out core.SendWhatsAppOutput, err error, start time.Time) {
	provider := out.Provider
	if provider == "" {
		provider = "unknown"
	}
	if errors.Is(err, core.ErrNotConfigured) {
		writeError(w, http.StatusServiceUnavailable, "whatsapp delivery not configured")
		return
	}
	var valErr *core.ValidationError
	if errors.As(err, &valErr) {
		writeError(w, http.StatusBadRequest, valErr.Message)
		return
	}
	if errors.Is(err, core.ErrTemplateNotFound) {
		slog.Warn("whatsapp template not found",
			"service", out.Service,
			"provider", provider,
			"hint", "if using Meta installation defaults, set HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE and HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE",
		)
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	if errors.Is(err, core.ErrLocaleNotAvailable) {
		writeError(w, http.StatusBadRequest, "locale not available")
		return
	}
	if errors.Is(err, core.ErrGenerationBusy) {
		busyErr := &core.ServiceBusyError{RetryAfter: time.Second, Message: err.Error()}
		retrySec := retryAfterSeconds(busyErr.RetryAfter)
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": busyErr.Message, "retry_after_seconds": retrySec})
		return
	}
	var busyErr *core.ServiceBusyError
	if errors.As(err, &busyErr) {
		retrySec := retryAfterSeconds(busyErr.RetryAfter)
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		s.metrics.recordDelivery("whatsapp", provider, out.Service, "limited")
		slog.Warn("whatsapp delivery busy",
			"service", out.Service,
			"template", out.Template,
			"locale", out.Locale,
			"channel", "whatsapp",
			"provider", provider,
			"to", out.MaskedTo,
			"result", "limited",
			"duration_ms", float64(time.Since(start).Microseconds())/1000,
		)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": busyErr.Message, "retry_after_seconds": retrySec})
		return
	}
	var rlErr *core.RateLimitedError
	if errors.As(err, &rlErr) {
		retrySec := retryAfterSeconds(rlErr.RetryAfter)
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		s.metrics.recordDelivery("whatsapp", provider, out.Service, "limited")
		slog.Info("whatsapp delivery",
			"service", out.Service,
			"template", out.Template,
			"locale", out.Locale,
			"channel", "whatsapp",
			"provider", provider,
			"to", out.MaskedTo,
			"result", "limited",
			"duration_ms", float64(time.Since(start).Microseconds())/1000,
		)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": rlErr.Message, "retry_after_seconds": retrySec})
		return
	}
	if errors.Is(err, core.ErrStorageUnavailable) {
		slog.Error("whatsapp delivery storage failure", "service", out.Service, "provider", provider, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}

	var dErr *core.DeliveryError
	if errors.As(err, &dErr) {
		durMs := float64(time.Since(start).Microseconds()) / 1000
		switch dErr.Kind {
		case core.ErrorKindRecipient:
			s.metrics.recordDelivery("whatsapp", provider, out.Service, "rejected")
			s.metrics.recordDeliveryStatus("whatsapp", provider, string(core.StatusFailed))
			slog.Warn("whatsapp delivery rejected",
				"service", out.Service, "template", out.Template, "locale", out.Locale,
				"channel", "whatsapp", "provider", provider, "delivery_id", out.DeliveryID, "to", out.MaskedTo,
				"result", "rejected", "provider_code", dErr.ProviderCode, "duration_ms", durMs,
			)
			writeError(w, http.StatusUnprocessableEntity, "recipient cannot be reached on whatsapp")
			return
		case core.ErrorKindThrottled:
			s.metrics.recordDelivery("whatsapp", provider, out.Service, "failed")
			s.metrics.recordDeliveryStatus("whatsapp", provider, string(core.StatusFailed))
			if dErr.RetryAfter > 0 {
				retrySec := retryAfterSeconds(dErr.RetryAfter)
				w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			}
			slog.Warn("whatsapp delivery throttled",
				"service", out.Service, "template", out.Template, "locale", out.Locale,
				"channel", "whatsapp", "provider", provider, "delivery_id", out.DeliveryID, "to", out.MaskedTo,
				"result", "failed", "provider_code", dErr.ProviderCode, "duration_ms", durMs,
			)
			writeError(w, http.StatusServiceUnavailable, "whatsapp delivery temporarily throttled")
			return
		default:
			metricResult := "failed"
			if dErr.Kind == core.ErrorKindRejected {
				metricResult = "rejected"
			}
			s.metrics.recordDelivery("whatsapp", provider, out.Service, metricResult)
			s.metrics.recordDeliveryStatus("whatsapp", provider, string(core.StatusFailed))
			slog.Error("whatsapp delivery failed",
				"service", out.Service, "template", out.Template, "locale", out.Locale,
				"channel", "whatsapp", "provider", provider, "delivery_id", out.DeliveryID, "to", out.MaskedTo,
				"result", metricResult, "kind", dErr.Kind, "provider_code", dErr.ProviderCode, "duration_ms", durMs,
			)
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"service":  out.Service,
				"owner":    out.Owner,
				"channel":  "whatsapp",
				"provider": provider,
				"sent":     false,
				"error":    "whatsapp delivery failed",
			})
			return
		}
	}

	s.metrics.recordDelivery("whatsapp", provider, out.Service, "failed")
	slog.Error("whatsapp delivery failed", "service", out.Service, "provider", provider, "delivery_id", out.DeliveryID, "to", out.MaskedTo, "result", "failed", "error", err)
	writeJSON(w, http.StatusBadGateway, map[string]any{
		"service":  out.Service,
		"owner":    out.Owner,
		"channel":  "whatsapp",
		"provider": provider,
		"sent":     false,
		"error":    "whatsapp delivery failed",
	})
}
