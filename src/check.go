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
	"codegen/internal/delivery/whatsapp"
)

func runCheck(args []string) (string, error) {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	templatesFlag := fs.String("templates", "", "override HEDWIG_TEMPLATES_DIR")
	onlineFlag := fs.Bool("online", false, "verify WhatsApp templates against Meta Graph API")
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
			fmt.Fprintf(&b, "config: ok (%s [source=%s], cooldown=%ds, max_per_recipient_per_hour=%d)\n",
				cfgPathRes.Path, cfgPathRes.Source, cfg.Limits.SendCooldownSeconds, cfg.Limits.SendMaxPerRecipientPerHour)
		} else {
			fmt.Fprintf(&b, "config: defaults used (%s [source=%s] not found; not created)\n", cfgPathRes.Path, cfgPathRes.Source)
		}
	}

	waCfg, waErr := config.LoadWhatsAppFromEnv()
	if waErr != nil {
		errs = append(errs, fmt.Sprintf("whatsapp: %v", waErr))
	} else {
		fmt.Fprintf(&b, "whatsapp: sending=%t webhooks=%t api_version=%s timeout=%s\n",
			waCfg.SendingEnabled(), waCfg.WebhooksEnabled(), waCfg.APIVersion, waCfg.Timeout)
	}

	tmplRes, tmplExists, tmplWarnings, userDirErr := config.ResolveTemplatesDir(*templatesFlag)
	for _, w := range tmplWarnings {
		fmt.Fprintf(&b, "warning: %s is deprecated; use %s\n", w.OldName, w.NewName)
	}

	var loadedCatalog *catalog.Catalog
	if userDirErr != nil {
		if waErr == nil && waCfg.SendingEnabled() {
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
			errs = append(errs, "whatsapp online: invalid whatsapp environment")
		} else if loadedCatalog == nil {
			b.WriteString("whatsapp online: skipped (no templates loaded)\n")
		} else {
			refs := loadedCatalog.WhatsAppTemplateRefs()
			if len(refs) == 0 {
				b.WriteString("whatsapp online: skipped (0 whatsapp templates referenced)\n")
			} else {
				apiRefs := make([]whatsapp.TemplateRef, 0, len(refs))
				for _, r := range refs {
					apiRefs = append(apiRefs, whatsapp.TemplateRef{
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
				results, onlineErr := whatsapp.VerifyTemplatesOnline(ctx, &whatsapp.Config{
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
					fmt.Fprintf(&b, "whatsapp online: ok (%s.%s [%s] -> %s/%s status=%s category=%s ttl=%s code_expiration=%s)\n",
						res.Service, res.Template, res.Locale, res.TemplateName, res.Language, res.Status, res.Category, ttlStr, expStr)
					for _, w := range res.Warnings {
						fmt.Fprintf(&b, "warning: %s.%s (%s): %s\n", res.Service, res.Template, res.Locale, w)
					}
				}
				if onlineErr != nil {
					errs = append(errs, fmt.Sprintf("whatsapp online: %v", onlineErr))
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
