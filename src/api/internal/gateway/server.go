package gateway

import (
	"net/http"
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
	catalogEditor    core.TemplateCatalogEditor
	consoleUsername  string
	consolePassword  string
	consoleDiag      ConsoleDiagnostics
	logBuffer        *ConsoleLogBuffer
	buildType        string
}

// WithTemplates sets the template resolver for delivery channels.
func WithTemplates(t core.TemplateResolver) Option {
	return func(o *serverOptions) {
		o.templates = t
		if ci, ok := t.(core.CatalogInspector); ok {
			o.catalogInspector = ci
		}
		if editor, ok := t.(core.TemplateCatalogEditor); ok {
			o.catalogEditor = editor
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

// WithConsoleLogs attaches the in-memory application log buffer to the console.
func WithConsoleLogs(buffer *ConsoleLogBuffer) Option {
	return func(o *serverOptions) { o.logBuffer = buffer }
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
	catalogEditor    core.TemplateCatalogEditor
	consoleSessions  *consoleSessionManager
	consoleDiag      ConsoleDiagnostics
	logBuffer        *ConsoleLogBuffer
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
		catalogEditor:    cfg.catalogEditor,
		consoleSessions:  newConsoleSessionManager(cfg.consoleUsername, cfg.consolePassword, cfg.now),
		consoleDiag:      cfg.consoleDiag,
		logBuffer:        cfg.logBuffer,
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
	mux.HandleFunc("GET /hedwig/console/api/logs", s.consoleLogs)
	mux.HandleFunc("GET /hedwig/console/api/templates", s.consoleTemplates)
	mux.HandleFunc("GET /hedwig/console/api/templates/{service}", s.consoleGetTemplate)
	mux.HandleFunc("PUT /hedwig/console/api/templates/{service}", s.consoleSaveTemplate)
	mux.HandleFunc("DELETE /hedwig/console/api/templates/{service}", s.consoleDeleteTemplate)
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
