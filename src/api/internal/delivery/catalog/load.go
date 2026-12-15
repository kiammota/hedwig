package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"hedwig/internal/core"
)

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

// ValidateYAML validates a service template YAML document in memory without touching disk.
func (c *Catalog) ValidateYAML(service string, raw []byte) error {
	if !core.ServiceNamePattern.MatchString(service) {
		return fmt.Errorf("invalid service slug %q", service)
	}
	_, err := parseTemplateYAML(service+".yaml", service, raw)
	return err
}
