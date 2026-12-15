package gateway

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"hedwig/internal/core"
)

// ConsoleDiagnostics holds non-secret installation metadata for the web console.
// Evolution API key, webhook secret, and instance name are intentionally excluded.
type ConsoleDiagnostics struct {
	AppVersion                  string
	ConfigPath                  string
	ConfigSource                string
	TemplatesDir                string
	TemplatesDirExists          bool
	WhatsAppSendingEnabled      bool
	WhatsAppWebhooks            bool
	WhatsAppPhoneNumberID       string
	WhatsAppWABAID              string
	WhatsAppAPIVersion          string
	WhatsAppDefaultProvider     string
	WhatsAppProviderSource      string
	WhatsAppAllowDefaults       bool
	WhatsAppDefaultLocale       string
	WhatsAppMetaEnabled         bool
	WhatsAppMetaDefaultTemplate string
	WhatsAppMetaDefaultLanguage string
	WhatsAppEvolutionEnabled    bool
	WhatsAppEvolutionWebhooks   bool
	EmailEnabled                bool
	SMTPHost                    string
	SMTPPort                    int
	SMTPSecurity                string
}

type consoleDeliveryDTO struct {
	DeliveryID      string              `json:"delivery_id"`
	Service         string              `json:"service"`
	Owner           string              `json:"owner"`
	Channel         core.Channel        `json:"channel"`
	Provider        string              `json:"provider,omitempty"`
	Template        string              `json:"template"`
	Locale          string              `json:"locale"`
	RecipientMasked string              `json:"recipient_masked"`
	Status          core.DeliveryStatus `json:"status"`
	ErrorCode       *int                `json:"error_code"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
	ExpiresAt       time.Time           `json:"expires_at"`
}

func toConsoleDeliveryDTO(d core.Delivery) consoleDeliveryDTO {
	return consoleDeliveryDTO{
		DeliveryID:      d.ID,
		Service:         d.Service,
		Owner:           d.Owner,
		Channel:         d.Channel,
		Provider:        d.Provider,
		Template:        d.Template,
		Locale:          d.Locale,
		RecipientMasked: d.RecipientMasked,
		Status:          d.Status,
		ErrorCode:       d.ErrorCode,
		CreatedAt:       d.CreatedAt,
		UpdatedAt:       d.UpdatedAt,
		ExpiresAt:       d.ExpiresAt,
	}
}

func (s *server) consoleWhatsAppPayload() map[string]any {
	evoPayload := map[string]any{
		"enabled":          s.consoleDiag.WhatsAppEvolutionEnabled,
		"webhooks_enabled": s.consoleDiag.WhatsAppEvolutionWebhooks,
		"unofficial":       true,
	}
	if s.evoHealth != nil {
		snap := s.evoHealth.Snapshot()
		evoPayload["connection_known"] = snap.Known
		evoPayload["connection_open"] = snap.Open
		if snap.State != "" {
			evoPayload["connection_state"] = snap.State
		} else {
			evoPayload["connection_state"] = "unknown"
		}
		if !snap.LastCheck.IsZero() {
			evoPayload["last_check"] = snap.LastCheck
		}
		if !snap.LastChange.IsZero() {
			evoPayload["last_change"] = snap.LastChange
		}
	} else {
		evoPayload["connection_known"] = false
		evoPayload["connection_open"] = false
		evoPayload["connection_state"] = "unknown"
	}

	metaEnabled := s.consoleDiag.WhatsAppMetaEnabled || (s.consoleDiag.WhatsAppSendingEnabled && !s.consoleDiag.WhatsAppEvolutionEnabled)

	return map[string]any{
		"sending_enabled":  s.consoleDiag.WhatsAppSendingEnabled,
		"webhooks_enabled": s.consoleDiag.WhatsAppWebhooks,
		"phone_number_id":  s.consoleDiag.WhatsAppPhoneNumberID,
		"waba_id":          s.consoleDiag.WhatsAppWABAID,
		"api_version":      s.consoleDiag.WhatsAppAPIVersion,
		"default_provider": s.consoleDiag.WhatsAppDefaultProvider,
		"provider_source":  s.consoleDiag.WhatsAppProviderSource,
		"allow_defaults":   s.consoleDiag.WhatsAppAllowDefaults,
		"default_locale":   s.consoleDiag.WhatsAppDefaultLocale,
		"meta": map[string]any{
			"enabled":          metaEnabled,
			"webhooks_enabled": s.consoleDiag.WhatsAppWebhooks,
			"phone_number_id":  s.consoleDiag.WhatsAppPhoneNumberID,
			"waba_id":          s.consoleDiag.WhatsAppWABAID,
			"api_version":      s.consoleDiag.WhatsAppAPIVersion,
			"default_template": s.consoleDiag.WhatsAppMetaDefaultTemplate,
			"default_language": s.consoleDiag.WhatsAppMetaDefaultLanguage,
		},
		"evolution": evoPayload,
	}
}

func (s *server) consoleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.consoleSessions.enabled() {
		writeError(w, http.StatusServiceUnavailable, "console authentication is not configured")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "username and password are required")
		return
	}

	tok, exp, retryAfter, status := s.consoleSessions.authenticate(clientIP(r), username, req.Password)
	switch status {
	case http.StatusTooManyRequests:
		retrySec := int(math.Ceil(retryAfter.Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":               "too many login attempts; try again later",
			"retry_after_seconds": retrySec,
		})
		return
	case http.StatusUnauthorized:
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	case http.StatusServiceUnavailable:
		writeError(w, http.StatusServiceUnavailable, "console authentication is not configured")
		return
	case http.StatusInternalServerError:
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"username":      username,
		"expires_at":    exp,
	})
}

func (s *server) consoleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(consoleSessionCookieName); err == nil {
		s.consoleSessions.revoke(c.Value)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}

func (s *server) consoleSessionStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":    true,
		"username":         consoleUserFromContext(r.Context()),
		"admin_authorized": adminAuthorizedFromContext(r.Context()),
	})
}

func (s *server) consoleOverview(w http.ResponseWriter, r *http.Request) {
	pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	storageOK := s.services.Ping(pingCtx) == nil

	svcs, err := s.services.List(r.Context())
	if err != nil {
		slog.Error("console overview failed to list services", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	activeServices := 0
	for _, svc := range svcs {
		if svc.Active {
			activeServices++
		}
	}

	sum, err := s.deliveries.SummarizeDeliveries(r.Context(), 10)
	if err != nil {
		slog.Error("console overview failed to summarize deliveries", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}

	var tmplServices, tmplCount, localeCount int
	if s.catalogInspector != nil {
		summaries := s.catalogInspector.CatalogSummary()
		tmplServices = len(summaries)
		for _, svc := range summaries {
			tmplCount += len(svc.Templates)
			for _, t := range svc.Templates {
				localeCount += len(t.Email) + len(t.WhatsApp)
			}
		}
	}

	recentFails := make([]consoleDeliveryDTO, 0, len(sum.RecentFails))
	for _, d := range sum.RecentFails {
		recentFails = append(recentFails, toConsoleDeliveryDTO(d))
	}

	byStatus := map[string]int64{
		string(core.StatusPending):   sum.ByStatus[core.StatusPending],
		string(core.StatusAccepted):  sum.ByStatus[core.StatusAccepted],
		string(core.StatusSent):      sum.ByStatus[core.StatusSent],
		string(core.StatusDelivered): sum.ByStatus[core.StatusDelivered],
		string(core.StatusRead):      sum.ByStatus[core.StatusRead],
		string(core.StatusFailed):    sum.ByStatus[core.StatusFailed],
		string(core.StatusReported):  sum.ByStatus[core.StatusReported],
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": map[string]any{
			"api":         "ok",
			"storage_ok":  storageOK,
			"app_version": s.consoleDiag.AppVersion,
		},
		"services": map[string]any{
			"total":  len(svcs),
			"active": activeServices,
		},
		"templates": map[string]any{
			"services":  tmplServices,
			"templates": tmplCount,
			"locales":   localeCount,
		},
		"whatsapp": s.consoleWhatsAppPayload(),
		"email": map[string]any{
			"enabled":  s.consoleDiag.EmailEnabled,
			"host":     s.consoleDiag.SMTPHost,
			"port":     s.consoleDiag.SMTPPort,
			"security": s.consoleDiag.SMTPSecurity,
		},
		"deliveries": map[string]any{
			"total":           sum.Total,
			"by_status":       byStatus,
			"recent_failures": recentFails,
		},
	})
}

func (s *server) consoleTemplates(w http.ResponseWriter, _ *http.Request) {
	var services []core.ServiceTemplateSummary
	if s.catalogInspector != nil {
		services = s.catalogInspector.CatalogSummary()
	}
	if services == nil {
		services = []core.ServiceTemplateSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"templates_dir":        s.consoleDiag.TemplatesDir,
		"templates_dir_exists": s.consoleDiag.TemplatesDirExists,
		"services":             services,
	})
}

func (s *server) consoleGetTemplate(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if !core.ServiceNamePattern.MatchString(service) {
		writeError(w, http.StatusBadRequest, "invalid service slug")
		return
	}
	if s.catalogEditor == nil {
		writeError(w, http.StatusServiceUnavailable, "template editing is not available")
		return
	}
	active, listErr := s.consoleServiceExists(r, service)
	if listErr != nil {
		writeError(w, http.StatusServiceUnavailable, "service registry unavailable")
		return
	}
	if !active {
		writeError(w, http.StatusNotFound, "active service not found")
		return
	}
	document, exists, err := s.catalogEditor.ReadTemplate(service)
	if err != nil {
		slog.Error("console template read failed", "service", service, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to read template")
		return
	}
	if !exists {
		document = core.ServiceTemplateDocument{
			Service:       service,
			DefaultLocale: "pt-BR",
			Templates:     map[string]core.MessageTemplateDocument{},
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"exists": exists, "document": document})
}

func (s *server) consoleSaveTemplate(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if !core.ServiceNamePattern.MatchString(service) {
		writeError(w, http.StatusBadRequest, "invalid service slug")
		return
	}
	if s.catalogEditor == nil {
		writeError(w, http.StatusServiceUnavailable, "template editing is not available")
		return
	}
	exists, listErr := s.consoleServiceExists(r, service)
	if listErr != nil {
		writeError(w, http.StatusServiceUnavailable, "service registry unavailable")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "active service not found")
		return
	}
	var req struct {
		Document core.ServiceTemplateDocument `json:"document"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if err := s.catalogEditor.SaveTemplate(service, req.Document); err != nil {
		var validationErr *core.ValidationError
		if errors.As(err, &validationErr) {
			writeError(w, http.StatusBadRequest, validationErr.Message)
			return
		}
		slog.Error("console template save failed", "service", service, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to save template; check template directory permissions")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "service": service})
}

func (s *server) consoleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if !core.ServiceNamePattern.MatchString(service) {
		writeError(w, http.StatusBadRequest, "invalid service slug")
		return
	}
	if s.catalogEditor == nil {
		writeError(w, http.StatusServiceUnavailable, "template editing is not available")
		return
	}
	exists, listErr := s.consoleServiceExists(r, service)
	if listErr != nil {
		writeError(w, http.StatusServiceUnavailable, "service registry unavailable")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "active service not found")
		return
	}
	if err := s.catalogEditor.DeleteTemplate(service); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "template file not found")
			return
		}
		slog.Error("console template deletion failed", "service", service, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to delete template")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "service": service})
}

func (s *server) consoleServiceExists(r *http.Request, service string) (bool, error) {
	services, err := s.services.List(r.Context())
	if err != nil {
		return false, err
	}
	for _, item := range services {
		if item.Name == service && item.Active {
			return true, nil
		}
	}
	return false, nil
}

func (s *server) consoleValidateTemplate(w http.ResponseWriter, r *http.Request) {
	if s.catalogInspector == nil {
		writeError(w, http.StatusServiceUnavailable, "template catalog is not available")
		return
	}
	var req struct {
		Service string `json:"service"`
		YAML    string `json:"yaml"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	service := strings.TrimSpace(req.Service)
	if !core.ServiceNamePattern.MatchString(service) {
		writeError(w, http.StatusBadRequest, "invalid service slug")
		return
	}
	if strings.TrimSpace(req.YAML) == "" {
		writeError(w, http.StatusBadRequest, "yaml content is required")
		return
	}
	if err := s.catalogInspector.ValidateYAML(service, []byte(req.YAML)); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true})
}

func (s *server) consoleListDeliveries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := 1
	if rawPage := strings.TrimSpace(q.Get("page")); rawPage != "" {
		p, err := strconv.Atoi(rawPage)
		if err != nil || p < 1 {
			writeError(w, http.StatusBadRequest, "invalid page parameter")
			return
		}
		page = p
	}
	pageSize := 20
	if rawSize := strings.TrimSpace(q.Get("page_size")); rawSize != "" {
		ps, err := strconv.Atoi(rawSize)
		if err != nil || ps < 1 || ps > 100 {
			writeError(w, http.StatusBadRequest, "page_size must be between 1 and 100")
			return
		}
		pageSize = ps
	}
	channel := strings.TrimSpace(q.Get("channel"))
	if channel != "" && channel != string(core.ChannelEmail) && channel != string(core.ChannelWhatsApp) {
		writeError(w, http.StatusBadRequest, "invalid channel filter")
		return
	}
	status := strings.TrimSpace(q.Get("status"))
	if status != "" {
		switch core.DeliveryStatus(status) {
		case core.StatusPending, core.StatusAccepted, core.StatusSent, core.StatusDelivered, core.StatusRead, core.StatusFailed, core.StatusReported:
		default:
			writeError(w, http.StatusBadRequest, "invalid status filter")
			return
		}
	}
	serviceFilter := strings.TrimSpace(q.Get("service"))
	if serviceFilter != "" && !core.ServiceNamePattern.MatchString(serviceFilter) {
		writeError(w, http.StatusBadRequest, "invalid service filter")
		return
	}
	searchID := strings.TrimSpace(q.Get("q"))
	if len(searchID) > 64 {
		writeError(w, http.StatusBadRequest, "query too long")
		return
	}

	res, err := s.deliveries.ListDeliveries(r.Context(), core.DeliveryFilter{
		Service:  serviceFilter,
		Channel:  channel,
		Status:   status,
		Query:    searchID,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		slog.Error("console deliveries listing failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}

	items := make([]consoleDeliveryDTO, 0, len(res.Items))
	for _, d := range res.Items {
		items = append(items, toConsoleDeliveryDTO(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"total":       res.Total,
		"page":        res.Page,
		"page_size":   res.PageSize,
		"total_pages": res.TotalPages,
	})
}

func (s *server) consoleGetDelivery(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("delivery_id")
	item, err := s.deliveries.GetDeliveryAdmin(r.Context(), id)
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
		slog.Error("console delivery lookup failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, toConsoleDeliveryDTO(item))
}

func (s *server) consoleSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"app_version":          s.consoleDiag.AppVersion,
		"console_auth_enabled": s.consoleSessions.enabled(),
		"config_path":          s.consoleDiag.ConfigPath,
		"config_source":        s.consoleDiag.ConfigSource,
		"templates_dir":        s.consoleDiag.TemplatesDir,
		"templates_dir_exists": s.consoleDiag.TemplatesDirExists,
		"code_generation": map[string]any{
			"min_characters":  core.MinCodeLength,
			"max_characters":  core.MaxCodeLength,
			"max_regex_bytes": core.MaxRegexBytes,
		},
		"limits": map[string]any{
			"max_owner_length":                s.limits.MaxOwnerLength,
			"max_attempts":                    s.limits.MaxAttempts,
			"default_expiration_seconds":      s.limits.DefaultExpirationSeconds,
			"max_expiration_seconds":          s.limits.MaxExpirationSeconds,
			"max_body_bytes":                  s.limits.MaxBodyBytes,
			"send_cooldown_seconds":           s.limits.SendCooldownSeconds,
			"send_max_per_recipient_per_hour": s.limits.SendMaxPerRecipientPerHour,
			"evolution_max_per_minute":        s.limits.EvolutionMaxPerMinute,
		},
		"whatsapp": s.consoleWhatsAppPayload(),
		"email": map[string]any{
			"enabled":  s.consoleDiag.EmailEnabled,
			"host":     s.consoleDiag.SMTPHost,
			"port":     s.consoleDiag.SMTPPort,
			"security": s.consoleDiag.SMTPSecurity,
		},
		"management_notes": map[string]any{
			"mutable_via_console": []string{
				"Services (create, rotate API key, revoke)",
				"Service templates (create, edit, validate, delete)",
			},
			"requires_env_or_restart": []string{
				"Console administrator credentials (HEDWIG_CONSOLE_USERNAME / HEDWIG_CONSOLE_PASSWORD)",
				"WhatsApp Cloud API credentials and webhook secrets (HEDWIG_WHATSAPP_*)",
				"Evolution API credentials and webhook secret (HEDWIG_EVOLUTION_*)",
				"SMTP credentials (HEDWIG_SMTP_*)",
				"Operational limits (hedwig.toml)",
				"Template directory permissions and path (HEDWIG_TEMPLATES_DIR)",
			},
		},
	})
}
