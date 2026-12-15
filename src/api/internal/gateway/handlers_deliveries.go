package gateway

import (
	"errors"
	"log/slog"
	"net/http"

	"hedwig/internal/core"
)

func (s *server) getDelivery(w http.ResponseWriter, r *http.Request) {
	service := serviceFromContext(r.Context())
	id := r.PathValue("delivery_id")
	item, err := s.deliveries.GetDelivery(r.Context(), service, id)
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		if errors.Is(err, core.ErrDeliveryNotFound) {
			writeError(w, http.StatusNotFound, "delivery not found")
			return
		}
		slog.Error("delivery lookup failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, item)
}
