package gateway

import (
	"errors"
	"log/slog"
	"net/http"

	"hedwig/internal/core"
)

func (s *server) createService(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service     string `json:"service"`
		Description string `json:"description,omitempty"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	item, plain, err := s.services.Create(r.Context(), req.Service, req.Description)
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		if errors.Is(err, core.ErrDuplicateService) {
			writeError(w, http.StatusConflict, "service already exists")
			return
		}
		slog.Error("service creation failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"service": item.Name, "description": item.Description, "active": true, "api_key": plain, "created_at": item.CreatedAt, "updated_at": item.UpdatedAt})
}

func (s *server) listServices(w http.ResponseWriter, r *http.Request) {
	items, err := s.services.List(r.Context())
	if err != nil {
		slog.Error("service listing failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": items})
}

func (s *server) rotateServiceKey(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("service")
	plain, updated, err := s.services.RotateKey(r.Context(), name)
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		slog.Error("service key rotation failed", "service", name, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !updated {
		writeError(w, http.StatusNotFound, "service not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"service": name, "api_key": plain})
}

func (s *server) revokeService(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("service")
	updated, err := s.services.Revoke(r.Context(), name)
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		slog.Error("service revocation failed", "service", name, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !updated {
		writeError(w, http.StatusNotFound, "service not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
