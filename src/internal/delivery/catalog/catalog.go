package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/template"
	"text/template/parse"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"codegen/internal/core"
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

// LoadDir loads and validates all <service>.yaml / <service>.yml files in dir.
func LoadDir(dir string) (*Catalog, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("templates directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("templates path %q is not a directory", dir)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read templates directory %q: %w", dir, err)
	}

	cat := &Catalog{services: make(map[string]serviceTemplates)}
	seenFiles := make(map[string]string)

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}

		path := filepath.Join(dir, name)
		linfo, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("%s: stat failed: %w", path, err)
		}
		if !linfo.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: must be a regular file", path)
		}
		if linfo.Size() > MaxTemplateFileBytes {
			return nil, fmt.Errorf("%s: file exceeds maximum size of %d bytes", path, MaxTemplateFileBytes)
		}

		base := strings.TrimSuffix(strings.TrimSuffix(name, ".yaml"), ".yml")
		if !core.ServiceNamePattern.MatchString(base) {
			return nil, fmt.Errorf("%s: file base name %q is not a valid service slug", path, base)
		}
		if prev, dup := seenFiles[base]; dup {
			return nil, fmt.Errorf("%s: duplicate template file for service %q (already loaded %s)", path, base, prev)
		}
		seenFiles[base] = path

		svc, err := loadTemplateFile(path, base)
		if err != nil {
			return nil, err
		}
		cat.services[svc.service] = svc
	}

	return cat, nil
}

func loadTemplateFile(path, expectedService string) (serviceTemplates, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return serviceTemplates{}, fmt.Errorf("%s: read failed: %w", path, err)
	}
	return parseTemplateYAML(path, expectedService, data)
}

func parseTemplateYAML(path, expectedService string, data []byte) (serviceTemplates, error) {
	if len(data) > MaxTemplateFileBytes {
		return serviceTemplates{}, fmt.Errorf("%s: exceeds maximum size of %d bytes", path, MaxTemplateFileBytes)
	}
	var raw rawTemplateFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return serviceTemplates{}, fmt.Errorf("%s: invalid YAML: %w", path, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return serviceTemplates{}, fmt.Errorf("%s: unexpected extra YAML document", path)
	}

	if raw.Service != expectedService {
		return serviceTemplates{}, fmt.Errorf("%s: service %q does not match file name %q", path, raw.Service, expectedService)
	}
	if raw.DefaultLocale != "" && !core.LocaleTagPattern.MatchString(raw.DefaultLocale) {
		return serviceTemplates{}, fmt.Errorf("%s: invalid default_locale %q", path, raw.DefaultLocale)
	}
	if len(raw.Templates) == 0 {
		return serviceTemplates{}, fmt.Errorf("%s: templates map must not be empty", path)
	}

	waProvider := strings.ToLower(strings.TrimSpace(raw.WhatsAppProvider))
	if waProvider != "" && waProvider != "meta" && waProvider != "evolution" {
		return serviceTemplates{}, fmt.Errorf("%s: whatsapp_provider must be meta or evolution", path)
	}
	displayName := strings.TrimSpace(raw.DisplayName)
	if displayName != "" && core.HasControlChar(displayName) {
		return serviceTemplates{}, fmt.Errorf("%s: display_name must not contain control characters", path)
	}

	compiled := serviceTemplates{
		service:          raw.Service,
		displayName:      displayName,
		defaultLocale:    raw.DefaultLocale,
		whatsappProvider: waProvider,
		templates:        make(map[string]compiledTemplate, len(raw.Templates)),
	}

	for tmplName, tmplDef := range raw.Templates {
		if !core.TemplateNamePattern.MatchString(tmplName) {
			return serviceTemplates{}, fmt.Errorf("%s: invalid template name %q", path, tmplName)
		}
		if len(tmplDef.Email) == 0 && len(tmplDef.WhatsApp) == 0 {
			return serviceTemplates{}, fmt.Errorf("%s: template %q must define at least one channel (email or whatsapp)", path, tmplName)
		}

		declared := make(map[string]struct{}, len(tmplDef.Variables))
		for _, v := range tmplDef.Variables {
			if !core.VariableNamePattern.MatchString(v) {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has invalid variable name %q", path, tmplName, v)
			}
			if _, isReserved := core.ReservedEmailTemplateVars[v]; isReserved {
				return serviceTemplates{}, fmt.Errorf("%s: template %q cannot declare reserved variable %q", path, tmplName, v)
			}
			if _, dup := declared[v]; dup {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has duplicate variable %q", path, tmplName, v)
			}
			declared[v] = struct{}{}
		}

		var emailLocales map[string]compiledEmailLocale
		if len(tmplDef.Email) > 0 {
			if raw.DefaultLocale != "" {
				if _, ok := tmplDef.Email[raw.DefaultLocale]; !ok {
					return serviceTemplates{}, fmt.Errorf("%s: template %q is missing default_locale %q", path, tmplName, raw.DefaultLocale)
				}
			} else if len(tmplDef.Email) > 1 {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has multiple email locales without default_locale", path, tmplName)
			}

			allowed := make(map[string]struct{}, len(declared)+len(core.ReservedEmailTemplateVars))
			for k := range core.ReservedEmailTemplateVars {
				allowed[k] = struct{}{}
			}
			for k := range declared {
				allowed[k] = struct{}{}
			}

			dummy := map[string]string{
				"code":               "000000",
				"expires_in_minutes": "5",
				"expires_at":         "2026-01-01T00:00:00Z",
				"service":            raw.Service,
			}
			for v := range declared {
				dummy[v] = "x"
			}

			emailLocales = make(map[string]compiledEmailLocale, len(tmplDef.Email))
			for locale, entry := range tmplDef.Email {
				if !core.LocaleTagPattern.MatchString(locale) {
					return serviceTemplates{}, fmt.Errorf("%s: template %q has invalid locale %q", path, tmplName, locale)
				}

				fromTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "from_name", entry.FromName, allowed)
				if err != nil {
					return serviceTemplates{}, err
				}
				subjTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "subject", entry.Subject, allowed)
				if err != nil {
					return serviceTemplates{}, err
				}
				textTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "text", entry.Text, allowed)
				if err != nil {
					return serviceTemplates{}, err
				}

				if !treeReferencesField(textTmpl.Tree.Root, "code") {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text must reference {{.code}}", path, tmplName, locale)
				}

				renderedFrom, err := executeTextTemplate(fromTmpl, dummy)
				if err != nil {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q from_name render failed: %w", path, tmplName, locale, err)
				}
				if core.HasControlChar(renderedFrom) || utf8.RuneCountInString(renderedFrom) > maxFromNameChars {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q from_name must be single-line, <= %d chars, without control characters", path, tmplName, locale, maxFromNameChars)
				}

				renderedSubj, err := executeTextTemplate(subjTmpl, dummy)
				if err != nil {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q subject render failed: %w", path, tmplName, locale, err)
				}
				if renderedSubj == "" || core.HasControlChar(renderedSubj) || utf8.RuneCountInString(renderedSubj) > maxSubjectChars {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q subject must be non-empty, single-line, <= %d chars, without control characters", path, tmplName, locale, maxSubjectChars)
				}

				renderedText, err := executeTextTemplate(textTmpl, dummy)
				if err != nil {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text render failed: %w", path, tmplName, locale, err)
				}
				if utf8.RuneCountInString(renderedText) > maxTextChars {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text exceeds %d chars", path, tmplName, locale, maxTextChars)
				}
				if !strings.Contains(renderedText, "000000") {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text must output the code when rendered", path, tmplName, locale)
				}

				emailLocales[locale] = compiledEmailLocale{
					variables: declared,
					fromName:  fromTmpl,
					subject:   subjTmpl,
					text:      textTmpl,
				}
			}
		}

		var whatsappLocales map[string]core.WhatsAppTemplate
		if len(tmplDef.WhatsApp) > 0 {
			if raw.DefaultLocale != "" {
				if _, ok := tmplDef.WhatsApp[raw.DefaultLocale]; !ok {
					return serviceTemplates{}, fmt.Errorf("%s: template %q is missing default_locale %q", path, tmplName, raw.DefaultLocale)
				}
			} else if len(tmplDef.WhatsApp) > 1 {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has multiple whatsapp locales without default_locale", path, tmplName)
			}

			whatsappLocales = make(map[string]core.WhatsAppTemplate, len(tmplDef.WhatsApp))
			waAllowed := map[string]struct{}{
				"code":               {},
				"expires_in_text":    {},
				"expires_in_minutes": {},
				"expires_at":         {},
				"service":            {},
				"service_label":      {},
			}
			waDummy := map[string]string{
				"code":               "000000",
				"expires_in_text":    "5 minutes",
				"expires_in_minutes": "5",
				"expires_at":         "2026-12-12T00:00:00Z",
				"service":            raw.Service,
				"service_label":      "Service",
			}

			for locale, entry := range tmplDef.WhatsApp {
				if !core.LocaleTagPattern.MatchString(locale) {
					return serviceTemplates{}, fmt.Errorf("%s: template %q has invalid locale %q", path, tmplName, locale)
				}
				hasMeta := entry.TemplateName != "" || entry.Language != ""
				hasText := strings.TrimSpace(entry.Text) != ""
				if !hasMeta && !hasText {
					return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q must define template_name+language, text, or both", path, tmplName, locale)
				}
				if hasMeta {
					if !metaTemplateNamePattern.MatchString(entry.TemplateName) {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q has invalid template_name %q", path, tmplName, locale, entry.TemplateName)
					}
					if !metaLanguagePattern.MatchString(entry.Language) {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q has invalid language %q", path, tmplName, locale, entry.Language)
					}
				}
				expMins := 0
				if entry.CodeExpirationMinutes != nil {
					expMins = *entry.CodeExpirationMinutes
					if expMins < 1 || expMins > 90 {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q code_expiration_minutes must be between 1 and 90", path, tmplName, locale)
					}
				}
				if hasText {
					waTextTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "whatsapp.text", entry.Text, waAllowed)
					if err != nil {
						return serviceTemplates{}, err
					}
					if !treeReferencesField(waTextTmpl.Tree.Root, "code") {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q whatsapp.text must reference {{.code}}", path, tmplName, locale)
					}
					renderedWA, err := executeTextTemplate(waTextTmpl, waDummy)
					if err != nil {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q whatsapp.text render failed: %w", path, tmplName, locale, err)
					}
					if utf8.RuneCountInString(renderedWA) > 1000 {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q whatsapp.text exceeds 1000 chars", path, tmplName, locale)
					}
					if hasDisallowedControlChar(renderedWA) {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q whatsapp.text must not contain control characters other than newline", path, tmplName, locale)
					}
					if !strings.Contains(renderedWA, "000000") {
						return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q whatsapp.text must output the code when rendered", path, tmplName, locale)
					}
				}
				whatsappLocales[locale] = core.WhatsAppTemplate{
					TemplateName:          entry.TemplateName,
					Language:              entry.Language,
					CodeExpirationMinutes: expMins,
					Text:                  entry.Text,
				}
			}
		}

		compiled.templates[tmplName] = compiledTemplate{
			variables:       declared,
			emailLocales:    emailLocales,
			whatsappLocales: whatsappLocales,
		}
	}

	return compiled, nil
}

func executeTextTemplate(t *template.Template, data map[string]string) (string, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func parseAndCheckTemplate(path, tmplName, locale, field, src string, allowed map[string]struct{}) (*template.Template, error) {
	t, err := template.New(tmplName + ":" + locale + ":" + field).Option("missingkey=error").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("%s: template %q locale %q %s parse failed: %w", path, tmplName, locale, field, err)
	}
	if err := validateTemplateTree(t.Tree.Root, allowed); err != nil {
		return nil, fmt.Errorf("%s: template %q locale %q %s: %w", path, tmplName, locale, field, err)
	}
	return t, nil
}

func validateTemplateTree(node parse.Node, allowed map[string]struct{}) error {
	if node == nil {
		return nil
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, child := range n.Nodes {
			if err := validateTemplateTree(child, allowed); err != nil {
				return err
			}
		}
	case *parse.ActionNode:
		return validateTemplateTree(n.Pipe, allowed)
	case *parse.IfNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.RangeNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.WithNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.TemplateNode:
		return validateTemplateTree(n.Pipe, allowed)
	case *parse.PipeNode:
		if n == nil {
			return nil
		}
		for _, cmd := range n.Cmds {
			if err := validateTemplateTree(cmd, allowed); err != nil {
				return err
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if err := validateTemplateTree(arg, allowed); err != nil {
				return err
			}
		}
	case *parse.ChainNode:
		if err := validateTemplateTree(n.Node, allowed); err != nil {
			return err
		}
		if len(n.Field) > 0 {
			return fmt.Errorf("chained field access .%s is not allowed", strings.Join(n.Field, "."))
		}
	case *parse.FieldNode:
		if len(n.Ident) != 1 {
			return fmt.Errorf("nested field .%s is not allowed", strings.Join(n.Ident, "."))
		}
		if _, ok := allowed[n.Ident[0]]; !ok {
			return fmt.Errorf("undeclared variable %q", n.Ident[0])
		}
	}
	return nil
}

func treeReferencesField(node parse.Node, field string) bool {
	if node == nil {
		return false
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, child := range n.Nodes {
			if treeReferencesField(child, field) {
				return true
			}
		}
	case *parse.ActionNode:
		return treeReferencesField(n.Pipe, field)
	case *parse.IfNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.RangeNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.WithNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.TemplateNode:
		return treeReferencesField(n.Pipe, field)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if treeReferencesField(cmd, field) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if treeReferencesField(arg, field) {
				return true
			}
		}
	case *parse.ChainNode:
		return treeReferencesField(n.Node, field)
	case *parse.FieldNode:
		return len(n.Ident) == 1 && n.Ident[0] == field
	}
	return false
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

// ValidateYAML validates a service template YAML document in memory without touching disk.
func (c *Catalog) ValidateYAML(service string, raw []byte) error {
	if !core.ServiceNamePattern.MatchString(service) {
		return fmt.Errorf("invalid service slug %q", service)
	}
	_, err := parseTemplateYAML(service+".yaml", service, raw)
	return err
}

func hasDisallowedControlChar(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\n') || r == 0x7f {
			return true
		}
	}
	return false
}
