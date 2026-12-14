package gateway

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"codegen/internal/core"
	"codegen/internal/delivery/whatsapp"
)

func (s *server) whatsappWebhookVerify(w http.ResponseWriter, r *http.Request) {
	if s.waVerifyToken == "" || s.waAppSecret == "" {
		writeError(w, http.StatusNotFound, "webhooks not configured")
		return
	}
	q := r.URL.Query()
	if q.Get("hub.mode") != "subscribe" || !secureEqual(q.Get("hub.verify_token"), s.waVerifyToken) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, q.Get("hub.challenge"))
}

func (s *server) whatsappWebhookReceive(w http.ResponseWriter, r *http.Request) {
	if s.waAppSecret == "" || s.waVerifyToken == "" {
		writeError(w, http.StatusNotFound, "webhooks not configured")
		return
	}
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, whatsapp.MaxWebhookBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "webhook payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}

	if !whatsapp.VerifySignature(s.waAppSecret, raw, r.Header.Get("X-Hub-Signature-256")) {
		s.metrics.recordWhatsAppWebhookEvent("invalid_signature")
		writeError(w, http.StatusUnauthorized, "invalid signature")
		return
	}

	batch, err := whatsapp.ParseWebhook(raw)
	if err != nil {
		s.metrics.recordWhatsAppWebhookEvent("ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if batch.IgnoredObject {
		s.metrics.recordWhatsAppWebhookEvent("ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	for i := 0; i < batch.IgnoredCount; i++ {
		s.metrics.recordWhatsAppWebhookEvent("ignored")
	}

	for _, st := range batch.Statuses {
		deliv, updated, err := s.deliveries.ApplyStatusUpdate(r.Context(), st.ProviderMessageID, st.Status, st.ErrorCode)
		if err != nil {
			slog.Error("whatsapp webhook status update failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "storage unavailable")
			return
		}
		if updated {
			s.metrics.recordWhatsAppWebhookEvent("processed")
			s.metrics.recordDeliveryStatus("whatsapp", string(st.Status))
		} else if deliv.ID != "" {
			s.metrics.recordWhatsAppWebhookEvent("ignored")
		} else {
			s.metrics.recordWhatsAppWebhookEvent("unmatched")
		}
	}

	for _, btn := range batch.Buttons {
		deliv, updated, err := s.deliveries.ReportButton(r.Context(), btn.ContextMessageID)
		if err != nil {
			slog.Error("whatsapp webhook button update failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "storage unavailable")
			return
		}
		if updated {
			s.metrics.recordWhatsAppWebhookEvent("processed")
			s.metrics.recordDeliveryStatus("whatsapp", string(core.StatusReported))
			slog.Warn("whatsapp delivery reported as unrequested", "service", deliv.Service, "delivery_id", deliv.ID)
		} else if deliv.ID != "" {
			s.metrics.recordWhatsAppWebhookEvent("ignored")
		} else {
			s.metrics.recordWhatsAppWebhookEvent("unmatched")
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
