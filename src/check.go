package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"codegen/internal/config"
	"codegen/internal/delivery/catalog"
	"codegen/internal/delivery/whatsapp/evolution"
	"codegen/internal/delivery/whatsapp/meta"
)

func runCheck(args []string) (string, error) {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	templatesFlag := fs.String("templates", "", "override HEDWIG_TEMPLATES_DIR")
	onlineFlag := fs.Bool("online", false, "verify WhatsApp providers online (Meta templates and Evolution connection)")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() > 0 {
		return "", fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	var b strings.Builder
	var errs []string

	cfgPathRes, cfgWarnings, err := config.ResolveConfigPath()
	for _, w := range cfgWarnings {
		fmt.Fprintf(&b, "warning: %s is deprecated; use %s\n", w.OldName, w.NewName)
	}
	if err != nil {
		errs = append(errs, fmt.Sprintf("config: %v", err))
	} else {
		if cfgPathRes.Source == "legacy" {
			fmt.Fprintf(&b, "warning: using legacy config %s (new default is %s)\n", cfgPathRes.Path, cfgPathRes.NewPath)
		}
		cfg, exists, err := config.LoadReadOnly(cfgPathRes.Path)
		if err != nil {
			errs = append(errs, fmt.Sprintf("config: %v", err))
		} else if exists {
			fmt.Fprintf(&b, "config: ok (%s [source=%s], cooldown=%ds, max_per_recipient_per_hour=%d, evolution_max_per_minute=%d)\n",
				cfgPathRes.Path, cfgPathRes.Source, cfg.Limits.SendCooldownSeconds, cfg.Limits.SendMaxPerRecipientPerHour, cfg.Limits.EvolutionMaxPerMinute)
		} else {
			fmt.Fprintf(&b, "config: defaults used (%s [source=%s] not found; not created)\n", cfgPathRes.Path, cfgPathRes.Source)
		}
	}

	waCfg, waErr := config.LoadWhatsAppFromEnv()
	if waErr != nil {
		errs = append(errs, fmt.Sprintf("whatsapp meta: %v", waErr))
	}
	evoCfg, evoErr := config.LoadEvolutionFromEnv()
	if evoErr != nil {
		errs = append(errs, fmt.Sprintf("whatsapp evolution: %v", evoErr))
	}

	var defaultProvider, providerSource string
	if waErr == nil && evoErr == nil {
		var provErr error
		defaultProvider, providerSource, provErr = config.ResolveWhatsAppProvider(waCfg, evoCfg)
		if provErr != nil {
			errs = append(errs, fmt.Sprintf("whatsapp provider: %v", provErr))
		} else {
			dispProvider := defaultProvider
			if dispProvider == "" {
				dispProvider = "none"
			}
			fmt.Fprintf(&b, "whatsapp: provider=%s (source=%s) allow_defaults=%t default_locale=%s\n",
				dispProvider, providerSource, waCfg.AllowDefaults, waCfg.DefaultLocale)
		}
	}
	if waErr == nil {
		metaTmpl := waCfg.MetaDefaultTemplate
		if metaTmpl == "" {
			metaTmpl = "none"
		}
		fmt.Fprintf(&b, "whatsapp meta: sending=%t webhooks=%t api_version=%s timeout=%s default_template=%s\n",
			waCfg.SendingEnabled(), waCfg.WebhooksEnabled(), waCfg.APIVersion, waCfg.Timeout, metaTmpl)
	}
	if evoErr == nil {
		fmt.Fprintf(&b, "whatsapp evolution: sending=%t webhooks=%t timeout=%s delay_ms=%d\n",
			evoCfg.Enabled(), evoCfg.WebhooksEnabled(), evoCfg.Timeout, evoCfg.DelayMS)
		if evoCfg.Enabled() {
			b.WriteString("notice: Evolution API uses the WhatsApp Web protocol (unofficial connection; carries account restriction risk)\n")
		}
	}

	tmplRes, tmplExists, tmplWarnings, userDirErr := config.ResolveTemplatesDir(*templatesFlag)
	for _, w := range tmplWarnings {
		fmt.Fprintf(&b, "warning: %s is deprecated; use %s\n", w.OldName, w.NewName)
	}

	var loadedCatalog *catalog.Catalog
	if userDirErr != nil {
		if waErr == nil && waCfg.SendingEnabled() && !waCfg.AllowDefaults {
			errs = append(errs, fmt.Sprintf("templates: %v (set HEDWIG_TEMPLATES_DIR)", userDirErr))
		} else {
			fmt.Fprintf(&b, "templates: unavailable (%v; 0 services, 0 templates, 0 locales)\n", userDirErr)
		}
	} else if (tmplRes.Source == "env" || tmplRes.Source == "flag") && !tmplExists {
		errs = append(errs, fmt.Sprintf("templates: directory %q (source=%s) does not exist", tmplRes.Path, tmplRes.Source))
	} else if !tmplExists {
		fmt.Fprintf(&b, "templates: missing default (%s [source=%s]; 0 services, 0 templates, 0 locales)\n", tmplRes.Path, tmplRes.Source)
	} else {
		cat, err := catalog.LoadDir(tmplRes.Path)
		if err != nil {
			errs = append(errs, fmt.Sprintf("templates: %v", err))
		} else {
			loadedCatalog = cat
			if waErr == nil && evoErr == nil {
				cat.SetWhatsAppDefaults(catalog.WhatsAppDefaults{
					Provider:                  defaultProvider,
					AllowDefaults:             waCfg.AllowDefaults,
					MetaDefaultTemplate:       waCfg.MetaDefaultTemplate,
					MetaDefaultLanguage:       waCfg.MetaDefaultLanguage,
					MetaDefaultExpirationMins: waCfg.MetaDefaultCodeExpirationMins,
					DefaultLocale:             waCfg.DefaultLocale,
					ConfiguredProviders: map[string]bool{
						"meta":      waCfg.SendingEnabled(),
						"evolution": evoCfg.Enabled(),
					},
				})
				if err := cat.ValidateConfiguredProviders(); err != nil {
					errs = append(errs, fmt.Sprintf("templates: %v", err))
				}
			}
			st := cat.Stats()
			fmt.Fprintf(&b, "templates: ok (%s [source=%s]: %d services, %d templates, %d locales)\n",
				tmplRes.Path, tmplRes.Source, st.Services, st.Templates, st.Locales)
		}
	}

	smtpCfg, smtpWarnings, err := config.LoadSMTPFromEnv()
	for _, w := range smtpWarnings {
		fmt.Fprintf(&b, "warning: %s is deprecated; use %s\n", w.OldName, w.NewName)
	}
	if err != nil {
		errs = append(errs, fmt.Sprintf("smtp: %v", err))
	} else if smtpCfg == nil {
		b.WriteString("smtp: disabled (HEDWIG_SMTP_HOST unset)\n")
	} else {
		fmt.Fprintf(&b, "smtp: ok (host=%s port=%d security=%s timeout=%s from=%s)\n",
			smtpCfg.Host, smtpCfg.Port, smtpCfg.Security, smtpCfg.Timeout, smtpCfg.FromAddress)
	}

	if *onlineFlag {
		if waErr != nil {
			errs = append(errs, "whatsapp meta online: invalid whatsapp environment")
		} else if !waCfg.SendingEnabled() {
			b.WriteString("whatsapp meta online: skipped (not configured)\n")
		} else if loadedCatalog == nil {
			b.WriteString("whatsapp meta online: skipped (no templates loaded)\n")
		} else {
			refs := loadedCatalog.WhatsAppTemplateRefs()
			if len(refs) == 0 {
				b.WriteString("whatsapp meta online: skipped (0 whatsapp templates referenced)\n")
			} else {
				apiRefs := make([]meta.TemplateRef, 0, len(refs))
				for _, r := range refs {
					apiRefs = append(apiRefs, meta.TemplateRef{
						Service:               r.Service,
						Template:              r.Template,
						Locale:                r.Locale,
						TemplateName:          r.TemplateName,
						Language:              r.Language,
						CodeExpirationMinutes: r.CodeExpirationMinutes,
					})
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				results, onlineErr := meta.VerifyTemplatesOnline(ctx, &meta.Config{
					AccessToken:   waCfg.AccessToken,
					PhoneNumberID: waCfg.PhoneNumberID,
					WABAID:        waCfg.WABAID,
					APIVersion:    waCfg.APIVersion,
					APIBaseURL:    waCfg.APIBaseURL,
					Timeout:       waCfg.Timeout,
				}, apiRefs)
				for _, res := range results {
					ttlStr := "default"
					if res.TTLSeconds != nil {
						ttlStr = fmt.Sprintf("%ds", *res.TTLSeconds)
					}
					expStr := "none"
					if res.CodeExpirationMinutes != nil {
						expStr = fmt.Sprintf("%dm", *res.CodeExpirationMinutes)
					}
					fmt.Fprintf(&b, "whatsapp meta online: ok (%s.%s [%s] -> %s/%s status=%s category=%s ttl=%s code_expiration=%s)\n",
						res.Service, res.Template, res.Locale, res.TemplateName, res.Language, res.Status, res.Category, ttlStr, expStr)
					for _, w := range res.Warnings {
						fmt.Fprintf(&b, "warning: %s.%s (%s): %s\n", res.Service, res.Template, res.Locale, w)
					}
				}
				if onlineErr != nil {
					errs = append(errs, fmt.Sprintf("whatsapp meta online: %v", onlineErr))
				}
			}
		}

		if evoErr != nil {
			errs = append(errs, "whatsapp evolution online: invalid evolution environment")
		} else if !evoCfg.Enabled() {
			b.WriteString("whatsapp evolution online: skipped (not configured)\n")
		} else {
			evoSender, err := evolution.NewSender(&evolution.Config{
				URL:           evoCfg.URL,
				APIKey:        evoCfg.APIKey,
				Instance:      evoCfg.Instance,
				WebhookSecret: evoCfg.WebhookSecret,
				Timeout:       evoCfg.Timeout,
				DelayMS:       evoCfg.DelayMS,
			}, nil)
			if err != nil {
				errs = append(errs, fmt.Sprintf("whatsapp evolution online: %v", err))
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				state, err := evoSender.FetchConnectionState(ctx)
				if err != nil {
					errs = append(errs, fmt.Sprintf("whatsapp evolution online: %v", err))
				} else {
					fmt.Fprintf(&b, "whatsapp evolution online: ok (state=%s)\n", state)
					if state != "open" {
						errs = append(errs, fmt.Sprintf("whatsapp evolution online: connection state is %q (expected \"open\")", state))
					}
				}
			}
		}
	}

	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintf(&b, "error: %s\n", e)
		}
		return b.String(), fmt.Errorf("check failed: %s", strings.Join(errs, "; "))
	}

	return b.String(), nil
}
