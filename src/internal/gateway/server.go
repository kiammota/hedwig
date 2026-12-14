package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/delivery/whatsapp/evolution"
)

const (
	serviceContextKey         contextKey = "hedwig-service"
	consoleUserContextKey     contextKey = "hedwig-console-user"
	adminAuthorizedContextKey contextKey = "hedwig-admin-authorized"
)

type contextKey string

// Option configures optional dependencies on the HTTP gateway.
type Option func(*serverOptions)

type serverOptions struct {
	templates        core.TemplateResolver
	emailSender      core.Sender
	waSender         core.Sender
	evoSender        core.Sender
	waAppSecret      string
	waVerifyToken    string
	evoWebhookSecret string
	evoInstance      string
	evoHealth        *evolution.HealthCache
	now              func() time.Time
	catalogInspector core.CatalogInspector
	consoleUsername  string
	consolePassword  string
	consoleDiag      ConsoleDiagnostics
	buildType        string
}

// WithTemplates sets the template resolver for delivery channels.
func WithTemplates(t core.TemplateResolver) Option {
	return func(o *serverOptions) {
		o.templates = t
		if ci, ok := t.(core.CatalogInspector); ok {
			o.catalogInspector = ci
		}
	}
}

// WithConsoleAuth configures administrator credentials for the web console.
func WithConsoleAuth(username, password string) Option {
	return func(o *serverOptions) {
		o.consoleUsername = username
		o.consolePassword = password
	}
}

// WithConsoleDiagnostics provides non-secret installation metadata for the web console.
func WithConsoleDiagnostics(diag ConsoleDiagnostics) Option {
	return func(o *serverOptions) {
		o.consoleDiag = diag
	}
}

// WithEmailSender sets the outbound email sender.
func WithEmailSender(s core.Sender) Option {
	return func(o *serverOptions) { o.emailSender = s }
}

// WithWhatsAppSender sets the outbound Meta WhatsApp sender.
func WithWhatsAppSender(s core.Sender) Option {
	return func(o *serverOptions) { o.waSender = s }
}

// WithEvolutionSender sets the outbound Evolution API WhatsApp sender.
func WithEvolutionSender(s core.Sender) Option {
	return func(o *serverOptions) { o.evoSender = s }
}

// WithWhatsAppWebhooks enables Meta webhook verification and signature checking.
func WithWhatsAppWebhooks(appSecret, verifyToken string) Option {
	return func(o *serverOptions) {
		o.waAppSecret = appSecret
		o.waVerifyToken = verifyToken
	}
}

// WithEvolutionWebhooks enables Evolution API webhook secret checking and instance filtering.
func WithEvolutionWebhooks(secret, expectedInstance string) Option {
	return func(o *serverOptions) {
		o.evoWebhookSecret = secret
		o.evoInstance = expectedInstance
	}
}

// WithEvolutionHealth attaches the Evolution health cache to the gateway and metrics.
func WithEvolutionHealth(h *evolution.HealthCache) Option {
	return func(o *serverOptions) {
		o.evoHealth = h
	}
}

// WithBuildType sets the gateway build type ("dev" or "release", defaulting to "release").
func WithBuildType(buildType string) Option {
	return func(o *serverOptions) {
		if strings.EqualFold(strings.TrimSpace(buildType), "dev") {
			o.buildType = "dev"
		} else {
			o.buildType = "release"
		}
	}
}

// WithClock overrides the clock (intended for tests).
func WithClock(now func() time.Time) Option {
	return func(o *serverOptions) { o.now = now }
}

type server struct {
	codes            *core.Codes
	services         *core.Services
	deliveries       *core.Deliveries
	limits           core.Limits
	adminToken       string
	waAppSecret      string
	waVerifyToken    string
	evoWebhookSecret string
	evoInstance      string
	evoHealth        *evolution.HealthCache
	now              func() time.Time
	metrics          *requestMetrics
	catalogInspector core.CatalogInspector
	consoleSessions  *consoleSessionManager
	consoleDiag      ConsoleDiagnostics
	buildType        string
}

// NewServer constructs the HTTP handler with all routes, auth, and observability middleware.
func NewServer(store core.Store, limits core.Limits, adminToken string, opts ...Option) http.Handler {
	cfg := serverOptions{now: time.Now, buildType: "release"}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}

	deliveries := core.NewDeliveries(store, store, store, cfg.templates, cfg.emailSender, cfg.waSender, limits, cfg.now)
	if cfg.evoSender != nil {
		deliveries.RegisterSender(cfg.evoSender)
	}

	metrics := newRequestMetrics()
	metrics.evoHealth = cfg.evoHealth

	s := &server{
		codes:            core.NewCodes(store, limits, cfg.now),
		services:         core.NewServices(store, cfg.now),
		deliveries:       deliveries,
		limits:           limits,
		adminToken:       adminToken,
		waAppSecret:      cfg.waAppSecret,
		waVerifyToken:    cfg.waVerifyToken,
		evoWebhookSecret: cfg.evoWebhookSecret,
		evoInstance:      cfg.evoInstance,
		evoHealth:        cfg.evoHealth,
		now:              cfg.now,
		metrics:          metrics,
		catalogInspector: cfg.catalogInspector,
		consoleSessions:  newConsoleSessionManager(cfg.consoleUsername, cfg.consolePassword, cfg.now),
		consoleDiag:      cfg.consoleDiag,
		buildType:        cfg.buildType,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /hedwig", s.health)
	mux.HandleFunc("POST /hedwig/raw", s.raw)
	mux.HandleFunc("POST /hedwig", s.create)
	mux.HandleFunc("POST /hedwig/send/email", s.sendEmail)
	mux.HandleFunc("POST /hedwig/send/whatsapp", s.sendWhatsApp)
	mux.HandleFunc("GET /hedwig/deliveries/{delivery_id}", s.getDelivery)
	mux.HandleFunc("POST /hedwig/validate", s.validate)
	mux.HandleFunc("DELETE /hedwig/{owner}", s.remove)
	mux.HandleFunc("GET /hedwig/metrics", s.metrics.ServeHTTP)
	mux.HandleFunc("GET /hedwig/admin/services", s.listServices)
	mux.HandleFunc("POST /hedwig/admin/services", s.createService)
	mux.HandleFunc("POST /hedwig/admin/services/{service}/rotate-key", s.rotateServiceKey)
	mux.HandleFunc("DELETE /hedwig/admin/services/{service}", s.revokeService)
	mux.HandleFunc("GET /hedwig/webhooks/whatsapp", s.whatsappWebhookVerify)
	mux.HandleFunc("POST /hedwig/webhooks/whatsapp", s.whatsappWebhookReceive)
	mux.HandleFunc("POST /hedwig/webhooks/evolution", s.evolutionWebhookReceive)
	mux.HandleFunc("POST /hedwig/console/api/login", s.consoleLogin)
	mux.HandleFunc("POST /hedwig/console/api/logout", s.consoleLogout)
	mux.HandleFunc("GET /hedwig/console/api/session", s.consoleSessionStatus)
	mux.HandleFunc("GET /hedwig/console/api/overview", s.consoleOverview)
	mux.HandleFunc("GET /hedwig/console/api/templates", s.consoleTemplates)
	mux.HandleFunc("POST /hedwig/console/api/templates/validate", s.consoleValidateTemplate)
	mux.HandleFunc("GET /hedwig/console/api/deliveries", s.consoleListDeliveries)
	mux.HandleFunc("GET /hedwig/console/api/deliveries/{delivery_id}", s.consoleGetDelivery)
	mux.HandleFunc("GET /hedwig/console/api/settings", s.consoleSettings)
	staticHandler := newConsoleStaticHandler()
	mux.Handle("GET /hedwig/console", staticHandler)
	mux.Handle("GET /hedwig/console/", staticHandler)
	mux.Handle("GET /hedwig/console/assets/", staticHandler)
	if s.buildType == "dev" {
		mux.HandleFunc("GET /hedwig/swagger", serveSwaggerUI)
		mux.HandleFunc("GET /hedwig/swagger/", serveSwaggerUI)
		mux.HandleFunc("GET /hedwig/swagger/openapi.yaml", serveSwaggerSpec)
	}
	return withObservability(s.withAuth(mux), s.metrics)
}

func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, prefix))
}

func secureEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (s *server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Public health check, webhook endpoints, console static assets, and console login bypass bearer auth.
		if (r.Method == http.MethodGet && (r.URL.Path == "/hedwig" || r.URL.Path == "/hedwig/console" || r.URL.Path == "/hedwig/console/" || strings.HasPrefix(r.URL.Path, "/hedwig/console/assets/") ||
			(s.buildType == "dev" && (r.URL.Path == "/hedwig/swagger" || r.URL.Path == "/hedwig/swagger/" || r.URL.Path == "/hedwig/swagger/openapi.yaml")))) ||
			r.URL.Path == "/hedwig/webhooks/whatsapp" ||
			r.URL.Path == "/hedwig/webhooks/evolution" ||
			(r.Method == http.MethodPost && r.URL.Path == "/hedwig/console/api/login") {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/hedwig/console/api/logout" {
			if r.Header.Get("X-Requested-With") != "HedwigConsole" && bearerToken(r) == "" {
				writeError(w, http.StatusForbidden, "missing csrf header")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		token := bearerToken(r)
		if strings.HasPrefix(r.URL.Path, "/hedwig/admin/") || strings.HasPrefix(r.URL.Path, "/hedwig/console/api/") || r.URL.Path == "/hedwig/metrics" {
			hasAdminToken := false
			hasConsoleSession := false
			consoleUser := ""
			if token != "" {
				if !secureEqual(token, s.adminToken) {
					w.Header().Set("WWW-Authenticate", "Bearer")
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
				hasAdminToken = true
				consoleUser = "admin-token"
			}
			if c, err := r.Cookie(consoleSessionCookieName); err == nil {
				if user, ok := s.consoleSessions.validate(c.Value); ok {
					if !hasAdminToken && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Requested-With") != "HedwigConsole" {
						writeError(w, http.StatusForbidden, "missing csrf header")
						return
					}
					hasConsoleSession = true
					if consoleUser == "" {
						consoleUser = user
					}
				}
			}
			if !hasAdminToken && !hasConsoleSession {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			requiresAdminToken := strings.HasPrefix(r.URL.Path, "/hedwig/admin/") || r.URL.Path == "/hedwig/console/api/settings" || r.URL.Path == "/hedwig/metrics"
			if requiresAdminToken && !hasAdminToken {
				writeError(w, http.StatusForbidden, "admin token required")
				return
			}
			r.Header.Set("X-Hedwig-Internal-Service", "admin")
			ctx := context.WithValue(r.Context(), serviceContextKey, "admin")
			ctx = context.WithValue(ctx, consoleUserContextKey, consoleUser)
			ctx = context.WithValue(ctx, adminAuthorizedContextKey, hasAdminToken)
			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/hedwig") || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		service, ok, err := s.services.Authenticate(r.Context(), token)
		if err != nil {
			slog.Error("service authentication failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "authentication unavailable")
			return
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		r.Header.Set("X-Hedwig-Internal-Service", service)
		r = r.WithContext(context.WithValue(r.Context(), serviceContextKey, service))
		next.ServeHTTP(w, r)
	})
}

func serviceFromContext(ctx context.Context) string {
	service, _ := ctx.Value(serviceContextKey).(string)
	return service
}

func consoleUserFromContext(ctx context.Context) string {
	user, _ := ctx.Value(consoleUserContextKey).(string)
	return user
}

func adminAuthorizedFromContext(ctx context.Context) bool {
	ok, _ := ctx.Value(adminAuthorizedContextKey).(bool)
	return ok
}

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
		Digits int `json:"digits"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	code, err := s.codes.Raw(req.Digits)
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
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
		Digits            int    `json:"digits"`
		ExpirationSeconds *int   `json:"expiration_seconds,omitempty"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	service := serviceFromContext(r.Context())
	item, err := s.codes.Create(r.Context(), service, req.Owner, req.Digits, req.ExpirationSeconds)
	if err != nil {
		var valErr *core.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, valErr.Message)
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

func (s *server) sendEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner             string            `json:"owner"`
		To                string            `json:"to"`
		Digits            int               `json:"digits"`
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
		Digits:            req.Digits,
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
		retrySec := int(math.Ceil(rlErr.RetryAfter.Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		s.metrics.recordDelivery("email", "smtp", out.Service, "limited")
		slog.Info("email delivery", "service", out.Service, "template", out.Template, "locale", out.Locale, "to", out.MaskedTo, "result", "limited", "duration_ms", float64(time.Since(start).Microseconds())/1000)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": rlErr.Message, "retry_after_seconds": retrySec})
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
		Digits            int    `json:"digits"`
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
		Digits:            req.Digits,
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
	var busyErr *core.ServiceBusyError
	if errors.As(err, &busyErr) {
		retrySec := int(math.Ceil(busyErr.RetryAfter.Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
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
		retrySec := int(math.Ceil(rlErr.RetryAfter.Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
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
				retrySec := int(math.Ceil(dErr.RetryAfter.Seconds()))
				if retrySec < 1 {
					retrySec = 1
				}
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

func (s *server) readJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, s.limits.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
		}
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("response encoding failed", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
