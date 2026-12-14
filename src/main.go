package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"codegen/internal/config"
	"codegen/internal/delivery/catalog"
	"codegen/internal/delivery/email"
	"codegen/internal/delivery/whatsapp/evolution"
	"codegen/internal/delivery/whatsapp/meta"
	"codegen/internal/gateway"
	mongostore "codegen/internal/store/mongo"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "check" {
		report, err := runCheck(os.Args[2:])
		if report != "" {
			_, _ = fmt.Fprint(os.Stdout, report)
		}
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "test-send" {
		if err := runTestSend(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	if len(args) > 0 {
		slog.Error("unknown command or argument", "arg", args[0])
		os.Exit(1)
	}

	if err := run(); err != nil {
		slog.Error("application stopped", "error", err)
		os.Exit(1)
	}
}

func logEnvWarnings(warnings []config.EnvWarning) {
	seen := make(map[string]struct{}, len(warnings))
	for _, w := range warnings {
		if _, ok := seen[w.OldName]; ok {
			continue
		}
		seen[w.OldName] = struct{}{}
		slog.Warn("deprecated environment variable used", "old", w.OldName, "replacement", w.NewName)
	}
}

func run() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfgPathRes, cfgWarnings, err := config.ResolveConfigPath()
	logEnvWarnings(cfgWarnings)
	if err != nil {
		return err
	}
	if cfgPathRes.Source == "legacy" {
		slog.Warn("using legacy configuration file; migrate to the new path when ready",
			"legacy_path", cfgPathRes.Path,
			"new_path", cfgPathRes.NewPath,
		)
	}
	cfg, created, err := config.LoadOrCreate(cfgPathRes.Path)
	if err != nil {
		return err
	}
	if created {
		slog.Info("generated default configuration", "path", cfgPathRes.Path, "source", cfgPathRes.Source)
	} else {
		slog.Info("loaded configuration", "path", cfgPathRes.Path, "source", cfgPathRes.Source)
	}

	waCfg, err := config.LoadWhatsAppFromEnv()
	if err != nil {
		return fmt.Errorf("configure WhatsApp (Meta): %w", err)
	}
	evoCfg, err := config.LoadEvolutionFromEnv()
	if err != nil {
		return fmt.Errorf("configure WhatsApp (Evolution): %w", err)
	}
	defaultProvider, providerSource, err := config.ResolveWhatsAppProvider(waCfg, evoCfg)
	if err != nil {
		return fmt.Errorf("resolve WhatsApp provider: %w", err)
	}

	tmplRes, tmplExists, tmplWarnings, userDirErr := config.ResolveTemplatesDir("")
	logEnvWarnings(tmplWarnings)
	if tmplRes.Source == "env" && !tmplExists {
		return fmt.Errorf("templates directory %q (from env) does not exist", tmplRes.Path)
	}
	if userDirErr != nil && waCfg.SendingEnabled() && !waCfg.AllowDefaults {
		return fmt.Errorf("cannot resolve templates directory (%w); set HEDWIG_TEMPLATES_DIR", userDirErr)
	}

	var templates *catalog.Catalog
	if tmplExists {
		templates, err = catalog.LoadDir(tmplRes.Path)
		if err != nil {
			return fmt.Errorf("load templates: %w", err)
		}
		st := templates.Stats()
		slog.Info("loaded templates",
			"dir", tmplRes.Path,
			"source", tmplRes.Source,
			"services", st.Services,
			"templates", st.Templates,
			"locales", st.Locales,
		)
	} else {
		templates = catalog.NewEmpty()
		if tmplRes.Path != "" {
			slog.Info("templates directory not present; continuing with installation defaults", "dir", tmplRes.Path, "source", tmplRes.Source)
		}
	}

	configuredProviders := map[string]bool{
		"meta":      waCfg.SendingEnabled(),
		"evolution": evoCfg.Enabled(),
	}
	templates.SetWhatsAppDefaults(catalog.WhatsAppDefaults{
		Provider:                  defaultProvider,
		AllowDefaults:             waCfg.AllowDefaults,
		MetaDefaultTemplate:       waCfg.MetaDefaultTemplate,
		MetaDefaultLanguage:       waCfg.MetaDefaultLanguage,
		MetaDefaultExpirationMins: waCfg.MetaDefaultCodeExpirationMins,
		DefaultLocale:             waCfg.DefaultLocale,
		ConfiguredProviders:       configuredProviders,
	})
	if err := templates.ValidateConfiguredProviders(); err != nil {
		return fmt.Errorf("validate template providers: %w", err)
	}

	opts := []gateway.Option{
		gateway.WithTemplates(templates),
	}

	smtpCfg, smtpWarnings, err := config.LoadSMTPFromEnv()
	logEnvWarnings(smtpWarnings)
	if err != nil {
		return fmt.Errorf("configure SMTP: %w", err)
	}
	if smtpCfg == nil {
		slog.Info("email delivery disabled")
	} else {
		s, err := email.NewSMTSender(&email.Config{
			Host:        smtpCfg.Host,
			Port:        smtpCfg.Port,
			Security:    smtpCfg.Security,
			Username:    smtpCfg.Username,
			Password:    smtpCfg.Password,
			FromAddress: smtpCfg.FromAddress,
			Timeout:     smtpCfg.Timeout,
		})
		if err != nil {
			return fmt.Errorf("initialize SMTP sender: %w", err)
		}
		opts = append(opts, gateway.WithEmailSender(s))
		slog.Info("email delivery enabled", "host", smtpCfg.Host, "port", smtpCfg.Port, "security", smtpCfg.Security, "timeout", smtpCfg.Timeout.String())
	}

	if !waCfg.SendingEnabled() {
		slog.Info("whatsapp meta delivery disabled")
	} else {
		waSender, err := meta.NewSender(&meta.Config{
			AccessToken:   waCfg.AccessToken,
			PhoneNumberID: waCfg.PhoneNumberID,
			AppSecret:     waCfg.AppSecret,
			VerifyToken:   waCfg.VerifyToken,
			WABAID:        waCfg.WABAID,
			APIVersion:    waCfg.APIVersion,
			APIBaseURL:    waCfg.APIBaseURL,
			Timeout:       waCfg.Timeout,
		})
		if err != nil {
			return fmt.Errorf("initialize Meta WhatsApp sender: %w", err)
		}
		opts = append(opts, gateway.WithWhatsAppSender(waSender))
		slog.Info("whatsapp meta delivery enabled", "api_version", waCfg.APIVersion, "timeout", waCfg.Timeout.String())
		if !waCfg.WebhooksEnabled() {
			slog.Warn("whatsapp meta webhooks disabled; delivery tracking is off (set HEDWIG_WHATSAPP_APP_SECRET and HEDWIG_WHATSAPP_VERIFY_TOKEN to enable)")
		}
	}
	if waCfg.WebhooksEnabled() {
		opts = append(opts, gateway.WithWhatsAppWebhooks(waCfg.AppSecret, waCfg.VerifyToken))
		slog.Info("whatsapp meta webhooks enabled")
	}

	var evoSender *evolution.Sender
	var evoHealth *evolution.HealthCache
	if !evoCfg.Enabled() {
		slog.Info("whatsapp evolution delivery disabled")
	} else {
		evoHealth = evolution.NewHealthCache(time.Now)
		evoSender, err = evolution.NewSender(&evolution.Config{
			URL:           evoCfg.URL,
			APIKey:        evoCfg.APIKey,
			Instance:      evoCfg.Instance,
			WebhookSecret: evoCfg.WebhookSecret,
			Timeout:       evoCfg.Timeout,
			DelayMS:       evoCfg.DelayMS,
		}, evoHealth)
		if err != nil {
			return fmt.Errorf("initialize Evolution WhatsApp sender: %w", err)
		}
		opts = append(opts,
			gateway.WithEvolutionSender(evoSender),
			gateway.WithEvolutionHealth(evoHealth),
		)
		if evoCfg.WebhooksEnabled() {
			opts = append(opts, gateway.WithEvolutionWebhooks(evoCfg.WebhookSecret, evoCfg.Instance))
			slog.Info("whatsapp evolution webhooks enabled")
		} else {
			slog.Info("whatsapp evolution webhooks disabled (HEDWIG_EVOLUTION_WEBHOOK_SECRET unset)")
		}
		slog.Info("whatsapp evolution delivery enabled", "timeout", evoCfg.Timeout.String(), "delay_ms", evoCfg.DelayMS)
		slog.Warn("evolution whatsapp provider enabled (unofficial connection)",
			"notice", "Evolution API uses the WhatsApp Web protocol, which is unofficial and carries account restriction risk.",
		)
	}

	if defaultProvider != "" {
		slog.Info("whatsapp default provider resolved", "provider", defaultProvider, "source", providerSource, "allow_defaults", waCfg.AllowDefaults)
	}

	addr, addrWarnings := config.EnvWithAlias("HEDWIG_ADDR", "CODEGEN_ADDR")
	logEnvWarnings(addrWarnings)
	if addr == "" {
		addr = ":3060"
	}

	uri := os.Getenv("MONGODB_URI")
	if uri == "" {
		return errors.New("MONGODB_URI must be configured (use an authenticated MongoDB connection; TLS is required in production)")
	}

	adminToken, adminWarnings := config.EnvWithAlias("HEDWIG_ADMIN_TOKEN", "CODEGEN_ADMIN_TOKEN")
	logEnvWarnings(adminWarnings)
	if len(adminToken) < 32 {
		return errors.New("HEDWIG_ADMIN_TOKEN must be set to at least 32 characters")
	}

	consoleCfg, err := config.LoadConsoleFromEnv()
	if err != nil {
		return fmt.Errorf("configure console: %w", err)
	}
	if consoleCfg.Enabled() {
		opts = append(opts, gateway.WithConsoleAuth(consoleCfg.Username, consoleCfg.Password))
		slog.Info("web console authentication enabled")
	} else {
		slog.Info("web console login disabled (HEDWIG_CONSOLE_USERNAME/HEDWIG_CONSOLE_PASSWORD unset)")
	}

	diag := gateway.ConsoleDiagnostics{
		AppVersion:                  "2.2.0",
		ConfigPath:                  cfgPathRes.Path,
		ConfigSource:                cfgPathRes.Source,
		TemplatesDir:                tmplRes.Path,
		TemplatesDirExists:          tmplExists,
		WhatsAppSendingEnabled:      waCfg.SendingEnabled() || evoCfg.Enabled(),
		WhatsAppWebhooks:            waCfg.WebhooksEnabled(),
		WhatsAppPhoneNumberID:       waCfg.PhoneNumberID,
		WhatsAppWABAID:              waCfg.WABAID,
		WhatsAppAPIVersion:          waCfg.APIVersion,
		WhatsAppDefaultProvider:     defaultProvider,
		WhatsAppProviderSource:      providerSource,
		WhatsAppAllowDefaults:       waCfg.AllowDefaults,
		WhatsAppDefaultLocale:       waCfg.DefaultLocale,
		WhatsAppMetaEnabled:         waCfg.SendingEnabled(),
		WhatsAppMetaDefaultTemplate: waCfg.MetaDefaultTemplate,
		WhatsAppMetaDefaultLanguage: waCfg.MetaDefaultLanguage,
		WhatsAppEvolutionEnabled:    evoCfg.Enabled(),
		WhatsAppEvolutionWebhooks:   evoCfg.WebhooksEnabled(),
		EmailEnabled:                smtpCfg != nil,
	}
	if smtpCfg != nil {
		diag.SMTPHost = smtpCfg.Host
		diag.SMTPPort = smtpCfg.Port
		diag.SMTPSecurity = smtpCfg.Security
	}
	opts = append(opts, gateway.WithConsoleDiagnostics(diag))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(8 * time.Second))
	if err != nil {
		return fmt.Errorf("connect to MongoDB: %w", err)
	}
	defer func() {
		disCtx, disCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer disCancel()
		if err := client.Disconnect(disCtx); err != nil {
			slog.Error("MongoDB disconnect failed", "error", err)
		}
	}()

	store, err := mongostore.New(ctx, client.Database("codegen-codes"))
	if err != nil {
		return fmt.Errorf("initialize MongoDB store: %w", err)
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           gateway.NewServer(store, cfg.Limits, adminToken, opts...),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	pollerCtx, pollerCancel := context.WithCancel(context.Background())
	defer pollerCancel()
	if evoSender != nil && evoHealth != nil {
		evolution.StartPoller(pollerCtx, evoSender, evoHealth, 30*time.Second, 5*time.Second, nil)
	}

	stop, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-stop.Done()
		pollerCancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Error("HTTP shutdown failed", "error", err)
		}
	}()

	slog.Info("HTTP server listening", "address", addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutdownDone
	return nil
}
