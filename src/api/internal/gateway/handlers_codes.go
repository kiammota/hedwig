package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"hedwig/internal/core"
)

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.services.Ping(ctx); err != nil {
		slog.Error("health check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) raw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Regex string `json:"regex"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	code, err := s.codes.Raw(r.Context(), req.Regex)
	if err != nil {
		var rateErr *core.RateLimitedError
		if errors.As(err, &rateErr) {
			retrySec := retryAfterSeconds(rateErr.RetryAfter)
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": rateErr.Message, "retry_after_seconds": retrySec})
			return
		}
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		if writeServiceBusy(w, err) {
			return
		}
		slog.Error("code generation failed", "operation", "raw", "error", err)
		writeError(w, http.StatusInternalServerError, "code generation failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"service": serviceFromContext(r.Context()), "code": code})
}

func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner             string `json:"owner"`
		Regex             string `json:"regex"`
		ExpirationSeconds *int   `json:"expiration_seconds,omitempty"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	service := serviceFromContext(r.Context())
	item, err := s.codes.Create(r.Context(), service, req.Owner, req.Regex, req.ExpirationSeconds)
	if err != nil {
		var rateErr *core.RateLimitedError
		if errors.As(err, &rateErr) {
			retrySec := retryAfterSeconds(rateErr.RetryAfter)
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": rateErr.Message, "retry_after_seconds": retrySec})
			return
		}
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		if writeServiceBusy(w, err) {
			return
		}
		slog.Error("code creation failed", "operation", "create", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"service": item.Service, "owner": item.Owner, "code": item.Code, "expires_at": item.ExpiresAt})
}

func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner string `json:"owner"`
		Code  string `json:"code"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	service := serviceFromContext(r.Context())
	owner, valid, err := s.codes.Validate(r.Context(), service, req.Owner, req.Code)
	if err != nil {
		var rateErr *core.RateLimitedError
		if errors.As(err, &rateErr) {
			retrySec := retryAfterSeconds(rateErr.RetryAfter)
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": rateErr.Message, "retry_after_seconds": retrySec})
			return
		}
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		slog.Error("code validation failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"service": service, "owner": owner, "valid": valid})
}

func (s *server) remove(w http.ResponseWriter, r *http.Request) {
	service := serviceFromContext(r.Context())
	found, err := s.codes.Delete(r.Context(), service, r.PathValue("owner"))
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
			return
		}
		slog.Error("code deletion failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "code not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
