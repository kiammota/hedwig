package gateway

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"codegen/internal/core"
	"codegen/internal/delivery/whatsapp/evolution"
	"codegen/internal/delivery/whatsapp/meta"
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
	r.Body = http.MaxBytesReader(w, r.Body, meta.MaxWebhookBodyBytes)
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

	if !meta.VerifySignature(s.waAppSecret, raw, r.Header.Get("X-Hub-Signature-256")) {
		s.metrics.recordWhatsAppWebhookEvent("meta", "invalid_signature")
		writeError(w, http.StatusUnauthorized, "invalid signature")
		return
	}

	batch, err := meta.ParseWebhook(raw)
	if err != nil {
		s.metrics.recordWhatsAppWebhookEvent("meta", "ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if batch.IgnoredObject {
		s.metrics.recordWhatsAppWebhookEvent("meta", "ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	for i := 0; i < batch.IgnoredCount; i++ {
		s.metrics.recordWhatsAppWebhookEvent("meta", "ignored")
	}

	for _, st := range batch.Statuses {
		deliv, updated, err := s.deliveries.ApplyStatusUpdate(r.Context(), st.ProviderMessageID, st.Status, st.ErrorCode)
		if err != nil {
			slog.Error("whatsapp webhook status update failed", "provider", "meta", "error", err)
			writeError(w, http.StatusServiceUnavailable, "storage unavailable")
			return
		}
		if updated {
			s.metrics.recordWhatsAppWebhookEvent("meta", "processed")
			s.metrics.recordDeliveryStatus("whatsapp", "meta", string(st.Status))
		} else if deliv.ID != "" {
			s.metrics.recordWhatsAppWebhookEvent("meta", "ignored")
		} else {
			s.metrics.recordWhatsAppWebhookEvent("meta", "unmatched")
		}
	}

	for _, btn := range batch.Buttons {
		deliv, updated, err := s.deliveries.ReportButton(r.Context(), btn.ContextMessageID)
		if err != nil {
			slog.Error("whatsapp webhook button update failed", "provider", "meta", "error", err)
			writeError(w, http.StatusServiceUnavailable, "storage unavailable")
			return
		}
		if updated {
			s.metrics.recordWhatsAppWebhookEvent("meta", "processed")
			s.metrics.recordDeliveryStatus("whatsapp", "meta", string(core.StatusReported))
			slog.Warn("whatsapp delivery reported as unrequested", "provider", "meta", "service", deliv.Service, "delivery_id", deliv.ID)
		} else if deliv.ID != "" {
			s.metrics.recordWhatsAppWebhookEvent("meta", "ignored")
		} else {
			s.metrics.recordWhatsAppWebhookEvent("meta", "unmatched")
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) evolutionWebhookReceive(w http.ResponseWriter, r *http.Request) {
	if s.evoWebhookSecret == "" {
		writeError(w, http.StatusNotFound, "webhooks not configured")
		return
	}
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, evolution.MaxWebhookBodyBytes)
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

	if !evolution.VerifySecret(s.evoWebhookSecret, r.Header.Get("X-Hedwig-Webhook-Secret")) {
		s.metrics.recordWhatsAppWebhookEvent("evolution", "invalid_secret")
		writeError(w, http.StatusUnauthorized, "invalid webhook secret")
		return
	}

	batch, err := evolution.ParseWebhook(raw, s.evoInstance)
	if err != nil || batch.IgnoredInstance || batch.IgnoredEvent {
		s.metrics.recordWhatsAppWebhookEvent("evolution", "ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	for i := 0; i < batch.IgnoredCount; i++ {
		s.metrics.recordWhatsAppWebhookEvent("evolution", "ignored")
	}

	if batch.ConnectionState != "" {
		if s.evoHealth != nil {
			s.evoHealth.Update(batch.ConnectionState)
		}
		s.metrics.setEvolutionConnectionUp(batch.ConnectionState == "open")
		s.metrics.recordWhatsAppWebhookEvent("evolution", "processed")
		slog.Info("evolution connection state updated", "state", batch.ConnectionState)
	}

	for _, st := range batch.Statuses {
		deliv, updated, err := s.deliveries.ApplyStatusUpdate(r.Context(), st.ProviderMessageID, st.Status, nil)
		if err != nil {
			slog.Error("evolution webhook status update failed", "provider", "evolution", "error", err)
			writeError(w, http.StatusServiceUnavailable, "storage unavailable")
			return
		}
		if updated {
			s.metrics.recordWhatsAppWebhookEvent("evolution", "processed")
			s.metrics.recordDeliveryStatus("whatsapp", "evolution", string(st.Status))
		} else if deliv.ID != "" {
			s.metrics.recordWhatsAppWebhookEvent("evolution", "ignored")
		} else {
			s.metrics.recordWhatsAppWebhookEvent("evolution", "unmatched")
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
