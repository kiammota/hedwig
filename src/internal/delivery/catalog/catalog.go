package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"text/template"
	"unicode/utf8"

	"hedwig/internal/core"
)

const (
	MaxTemplateFileBytes = 256 * 1024
	maxSubjectChars      = 200
	maxFromNameChars     = 100
	maxTextChars         = 10000
)

var (
	metaTemplateNamePattern = regexp.MustCompile(`^[a-z0-9_]{1,512}$`)
	metaLanguagePattern     = regexp.MustCompile(`^[a-z]{2,3}(_[A-Za-z0-9]{2,8})*$`)
)

type rawTemplateFile struct {
	Service          string                    `yaml:"service"`
	DisplayName      string                    `yaml:"display_name"`
	DefaultLocale    string                    `yaml:"default_locale"`
	WhatsAppProvider string                    `yaml:"whatsapp_provider"`
	Templates        map[string]rawTemplateDef `yaml:"templates"`
}

type rawTemplateDef struct {
	Variables []string                          `yaml:"variables"`
	Email     map[string]rawEmailLocaleEntry    `yaml:"email"`
	WhatsApp  map[string]rawWhatsAppLocaleEntry `yaml:"whatsapp"`
}

type rawEmailLocaleEntry struct {
	FromName string `yaml:"from_name"`
	Subject  string `yaml:"subject"`
	Text     string `yaml:"text"`
}

type rawWhatsAppLocaleEntry struct {
	TemplateName          string `yaml:"template_name"`
	Language              string `yaml:"language"`
	CodeExpirationMinutes *int   `yaml:"code_expiration_minutes"`
	Text                  string `yaml:"text"`
}

type compiledEmailLocale struct {
	variables map[string]struct{}
	fromName  *template.Template
	subject   *template.Template
	text      *template.Template
}

func (c compiledEmailLocale) DeclaredVariables() map[string]struct{} {
	return c.variables
}

func (c compiledEmailLocale) Render(data map[string]string) (fromName, subject, text string, err error) {
	fromName, err = executeTextTemplate(c.fromName, data)
	if err != nil {
		return "", "", "", fmt.Errorf("render from_name: %w", err)
	}
	subject, err = executeTextTemplate(c.subject, data)
	if err != nil {
		return "", "", "", fmt.Errorf("render subject: %w", err)
	}
	text, err = executeTextTemplate(c.text, data)
	if err != nil {
		return "", "", "", fmt.Errorf("render text: %w", err)
	}
	if core.HasControlChar(fromName) || utf8.RuneCountInString(fromName) > maxFromNameChars {
		return "", "", "", errors.New("rendered from_name exceeds limits or contains control characters")
	}
	if core.HasControlChar(subject) || subject == "" || utf8.RuneCountInString(subject) > maxSubjectChars {
		return "", "", "", errors.New("rendered subject exceeds limits or contains control characters")
	}
	if utf8.RuneCountInString(text) > maxTextChars {
		return "", "", "", errors.New("rendered text exceeds character limit")
	}
	return fromName, subject, text, nil
}

type compiledTemplate struct {
	variables       map[string]struct{}
	emailLocales    map[string]compiledEmailLocale
	whatsappLocales map[string]core.WhatsAppTemplate
}

type serviceTemplates struct {
	service          string
	displayName      string
	defaultLocale    string
	whatsappProvider string
	templates        map[string]compiledTemplate
}

// WhatsAppDefaults configures installation-wide WhatsApp fallback behavior.
type WhatsAppDefaults struct {
	Provider                  string
	AllowDefaults             bool
	MetaDefaultTemplate       string
	MetaDefaultLanguage       string
	MetaDefaultExpirationMins int
	DefaultLocale             string
	ConfiguredProviders       map[string]bool
}

// Catalog holds validated service templates loaded from disk.
type Catalog struct {
	services map[string]serviceTemplates
	defaults WhatsAppDefaults
}

// NewEmpty returns an empty Catalog suitable for installation-default resolution.
func NewEmpty() *Catalog {
	return &Catalog{services: make(map[string]serviceTemplates)}
}

// SetWhatsAppDefaults configures installation-wide WhatsApp defaults on the catalog.
func (c *Catalog) SetWhatsAppDefaults(d WhatsAppDefaults) {
	if c == nil {
		return
	}
	if d.DefaultLocale == "" {
		d.DefaultLocale = "en"
	}
	if d.MetaDefaultLanguage == "" {
		d.MetaDefaultLanguage = "en_US"
	}
	c.defaults = d
}

// ValidateConfiguredProviders returns an error if any loaded service file selects an unconfigured whatsapp_provider.
func (c *Catalog) ValidateConfiguredProviders() error {
	if c == nil || len(c.defaults.ConfiguredProviders) == 0 {
		return nil
	}
	for _, svc := range c.services {
		if svc.whatsappProvider != "" && !c.defaults.ConfiguredProviders[svc.whatsappProvider] {
			return fmt.Errorf("service %q selects whatsapp_provider=%q which is not configured", svc.service, svc.whatsappProvider)
		}
	}
	return nil
}

// Stats summarizes loaded template counts.
type Stats struct {
	Services  int
	Templates int
	Locales   int
}

// WhatsAppTemplateRef identifies a WhatsApp template reference for online verification.
type WhatsAppTemplateRef struct {
	Service               string
	Template              string
	Locale                string
	TemplateName          string
	Language              string
	CodeExpirationMinutes int
}

// Stats returns aggregate counts across all loaded services.
func (c *Catalog) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	var st Stats
	st.Services = len(c.services)
	for _, svc := range c.services {
		st.Templates += len(svc.templates)
		for _, tmpl := range svc.templates {
			st.Locales += len(tmpl.emailLocales) + len(tmpl.whatsappLocales)
		}
	}
	return st
}

// WhatsAppTemplateRefs returns all WhatsApp template references in deterministic order.
func (c *Catalog) WhatsAppTemplateRefs() []WhatsAppTemplateRef {
	if c == nil {
		return nil
	}
	var refs []WhatsAppTemplateRef
	for svcName, svc := range c.services {
		for tmplName, tmpl := range svc.templates {
			for loc, wa := range tmpl.whatsappLocales {
				refs = append(refs, WhatsAppTemplateRef{
					Service:               svcName,
					Template:              tmplName,
					Locale:                loc,
					TemplateName:          wa.TemplateName,
					Language:              wa.Language,
					CodeExpirationMinutes: wa.CodeExpirationMinutes,
				})
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Service != refs[j].Service {
			return refs[i].Service < refs[j].Service
		}
		if refs[i].Template != refs[j].Template {
			return refs[i].Template < refs[j].Template
		}
		return refs[i].Locale < refs[j].Locale
	})
	return refs
}

// ResolveEmail resolves an email template for (service, tmplName, locale).
func (c *Catalog) ResolveEmail(service, tmplName, locale string) (core.EmailTemplate, string, error) {
	if c == nil {
		return nil, "", core.ErrTemplateNotFound
	}
	svc, ok := c.services[service]
	if !ok {
		return nil, "", core.ErrTemplateNotFound
	}
	tmpl, ok := svc.templates[tmplName]
	if !ok || len(tmpl.emailLocales) == 0 {
		return nil, "", core.ErrTemplateNotFound
	}
	if locale != "" {
		if entry, ok := tmpl.emailLocales[locale]; ok {
			return entry, locale, nil
		}
	}
	if svc.defaultLocale != "" {
		if entry, ok := tmpl.emailLocales[svc.defaultLocale]; ok {
			return entry, svc.defaultLocale, nil
		}
	}
	return nil, "", core.ErrLocaleNotAvailable
}

const (
	builtinEvolutionMsgEN   = "Your {{.service_label}} verification code is: {{.code}}\n\nIt expires in {{.expires_in_text}}. Do not share this code with anyone."
	builtinEvolutionMsgPTBR = "Seu código de verificação do {{.service_label}} é: {{.code}}\n\nEle expira em {{.expires_in_text}}. Não compartilhe este código com ninguém."
)

func normalizeBuiltinLocale(loc string) string {
	lower := strings.ToLower(strings.TrimSpace(loc))
	if lower == "pt" || strings.HasPrefix(lower, "pt-") {
		return "pt-BR"
	}
	return "en"
}

// ResolveWhatsApp resolves a WhatsApp template for (service, tmplName, locale).
func (c *Catalog) ResolveWhatsApp(service, tmplName, locale string) (core.WhatsAppTemplate, string, error) {
	var svc serviceTemplates
	var hasSvc bool
	if c != nil {
		svc, hasSvc = c.services[service]
	}

	provider := c.defaults.Provider
	if hasSvc && svc.whatsappProvider != "" {
		provider = svc.whatsappProvider
	}
	serviceLabel := core.TitleCaseSlug(service)
	if hasSvc && svc.displayName != "" {
		serviceLabel = svc.displayName
	}

	// 1. Check service file entry if present.
	if hasSvc {
		if tmpl, ok := svc.templates[tmplName]; ok && len(tmpl.whatsappLocales) > 0 {
			candidates := make([]string, 0, 4)
			if locale != "" {
				candidates = append(candidates, locale)
				if strings.EqualFold(locale, "pt") {
					candidates = append(candidates, "pt-BR")
				}
			}
			if svc.defaultLocale != "" {
				candidates = append(candidates, svc.defaultLocale)
			}
			if c.defaults.DefaultLocale != "" {
				candidates = append(candidates, c.defaults.DefaultLocale)
			}
			for _, cand := range candidates {
				if entry, ok := tmpl.whatsappLocales[cand]; ok {
					supportsProvider := provider == "" ||
						(provider == "meta" && entry.TemplateName != "") ||
						(provider == "evolution" && entry.Text != "")
					if supportsProvider {
						entry.Provider = provider
						entry.ServiceLabel = serviceLabel
						return entry, cand, nil
					}
				}
			}
			if !c.defaults.AllowDefaults {
				return core.WhatsAppTemplate{}, "", core.ErrLocaleNotAvailable
			}
		}
	}

	// 2. Fallback to installation defaults when allowed.
	if c != nil && c.defaults.AllowDefaults && provider != "" {
		effLocale := locale
		if effLocale == "" && hasSvc && svc.defaultLocale != "" {
			effLocale = svc.defaultLocale
		}
		if effLocale == "" {
			effLocale = c.defaults.DefaultLocale
		}
		if effLocale == "" {
			effLocale = "en"
		}

		switch provider {
		case "evolution":
			chosen := normalizeBuiltinLocale(effLocale)
			msg := builtinEvolutionMsgEN
			if chosen == "pt-BR" {
				msg = builtinEvolutionMsgPTBR
			}
			return core.WhatsAppTemplate{
				Provider:     "evolution",
				ServiceLabel: serviceLabel,
				Text:         msg,
				UsingDefault: true,
			}, chosen, nil
		case "meta":
			if c.defaults.MetaDefaultTemplate != "" {
				return core.WhatsAppTemplate{
					Provider:              "meta",
					ServiceLabel:          serviceLabel,
					TemplateName:          c.defaults.MetaDefaultTemplate,
					Language:              c.defaults.MetaDefaultLanguage,
					CodeExpirationMinutes: c.defaults.MetaDefaultExpirationMins,
					UsingDefault:          true,
				}, effLocale, nil
			}
			return core.WhatsAppTemplate{}, "", core.ErrTemplateNotFound
		}
	}

	return core.WhatsAppTemplate{}, "", core.ErrTemplateNotFound
}

// CatalogSummary returns a deterministic summary of all loaded services and templates.
func (c *Catalog) CatalogSummary() []core.ServiceTemplateSummary {
	if c == nil {
		return nil
	}
	svcNames := make([]string, 0, len(c.services))
	for name := range c.services {
		svcNames = append(svcNames, name)
	}
	sort.Strings(svcNames)

	out := make([]core.ServiceTemplateSummary, 0, len(svcNames))
	for _, svcName := range svcNames {
		svc := c.services[svcName]
		tmplNames := make([]string, 0, len(svc.templates))
		for tName := range svc.templates {
			tmplNames = append(tmplNames, tName)
		}
		sort.Strings(tmplNames)

		tmpls := make([]core.TemplateSummary, 0, len(tmplNames))
		for _, tName := range tmplNames {
			tmpl := svc.templates[tName]
			emailLocs := make([]core.EmailLocaleSummary, 0, len(tmpl.emailLocales))
			for loc := range tmpl.emailLocales {
				emailLocs = append(emailLocs, core.EmailLocaleSummary{Locale: loc})
			}
			sort.Slice(emailLocs, func(i, j int) bool { return emailLocs[i].Locale < emailLocs[j].Locale })

			waLocs := make([]core.WhatsAppLocaleSummary, 0, len(tmpl.whatsappLocales))
			for loc, wa := range tmpl.whatsappLocales {
				waLocs = append(waLocs, core.WhatsAppLocaleSummary{
					Locale:                loc,
					TemplateName:          wa.TemplateName,
					Language:              wa.Language,
					CodeExpirationMinutes: wa.CodeExpirationMinutes,
					HasText:               strings.TrimSpace(wa.Text) != "",
				})
			}
			sort.Slice(waLocs, func(i, j int) bool { return waLocs[i].Locale < waLocs[j].Locale })

			var vars []string
			for v := range tmpl.variables {
				vars = append(vars, v)
			}
			sort.Strings(vars)

			tmpls = append(tmpls, core.TemplateSummary{
				Name:      tName,
				Variables: vars,
				Email:     emailLocs,
				WhatsApp:  waLocs,
			})
		}

		out = append(out, core.ServiceTemplateSummary{
			Service:          svc.service,
			DisplayName:      svc.displayName,
			DefaultLocale:    svc.defaultLocale,
			WhatsAppProvider: svc.whatsappProvider,
			Templates:        tmpls,
		})
	}
	return out
}
