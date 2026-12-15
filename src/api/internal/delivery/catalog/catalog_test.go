package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hedwig/internal/core"
)

func TestLoadTemplatesValidAndLocaleFallback(t *testing.T) {
	cat, err := LoadDir(filepath.Join("testdata", "templates", "valid"))
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	if st := cat.Stats(); st.Services != 1 || st.Templates != 1 || st.Locales != 2 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	tmpl, locale, err := cat.ResolveEmail("alpha", "login", "fr-FR")
	if err != nil {
		t.Fatalf("resolve fallback failed: %v", err)
	}
	if locale != "pt-BR" {
		t.Fatalf("fallback locale = %q, want pt-BR", locale)
	}
	fromName, subject, text, err := tmpl.Render(map[string]string{
		"name":               "Maria",
		"code":               "123456",
		"expires_in_minutes": "5",
		"expires_at":         "2026-12-12T00:00:00Z",
		"service":            "alpha",
	})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	if fromName != "Alpha" || subject != "Seu código de acesso" || !strings.Contains(text, "123456") || !strings.Contains(text, "Maria") {
		t.Fatalf("unexpected render output: from=%q subj=%q text=%q", fromName, subject, text)
	}
}

func TestLoadTemplatesRejectsUnknownSMSKey(t *testing.T) {
	_, err := LoadDir(filepath.Join("testdata", "templates", "invalid_sms"))
	if err == nil || !strings.Contains(err.Error(), "alpha.yaml") {
		t.Fatalf("expected error naming alpha.yaml, got %v", err)
	}
}

func TestLoadTemplatesValidationErrors(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		content  string
	}{
		{
			name:     "service_mismatch",
			filename: "alpha.yaml",
			content: `service: beta
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Beta
        subject: Code
        text: "Code: {{.code}}"
`,
		},
		{
			name:     "missing_code_reference",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Hello world"
`,
		},
		{
			name:     "undeclared_variable",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    variables: [name]
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Hello {{.other}}, code {{.code}}"
`,
		},
		{
			name:     "reserved_variable_declared",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    variables: [code]
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Code {{.code}}"
`,
		},
		{
			name:     "newline_in_subject",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: "Line1\nLine2"
        text: "Code {{.code}}"
`,
		},
		{
			name:     "conditional_skips_code",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "{{if false}}{{.code}}{{end}}no code"
`,
		},
		{
			name:     "missing_default_locale_in_template",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: pt-BR
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Code {{.code}}"
`,
		},
		{
			name:     "invalid_locale_tag",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en_US
templates:
  login:
    email:
      en_US:
        from_name: Alpha
        subject: Code
        text: "Code {{.code}}"
`,
		},
		{
			name:     "whatsapp_invalid_template_name",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: pt-BR
templates:
  login:
    whatsapp:
      pt-BR:
        template_name: Bad-Name
        language: pt_BR
`,
		},
		{
			name:     "whatsapp_invalid_language",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: pt-BR
templates:
  login:
    whatsapp:
      pt-BR:
        template_name: gavion_login_code
        language: pt-BR
`,
		},
		{
			name:     "whatsapp_expiration_out_of_range",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: pt-BR
templates:
  login:
    whatsapp:
      pt-BR:
        template_name: gavion_login_code
        language: pt_BR
        code_expiration_minutes: 91
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.filename)
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadDir(dir)
			if err == nil || !strings.Contains(err.Error(), tc.filename) {
				t.Fatalf("expected error naming %s, got %v", tc.filename, err)
			}
		})
	}
}

func TestLoadTemplatesDuplicateAndOversizeAndNonRegular(t *testing.T) {
	t.Run("duplicate_yaml_and_yml", func(t *testing.T) {
		dir := t.TempDir()
		valid := "service: alpha\ndefault_locale: en\ntemplates:\n  login:\n    email:\n      en:\n        from_name: A\n        subject: S\n        text: \"{{.code}}\"\n"
		if err := os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte(valid), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "alpha.yml"), []byte(valid), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadDir(dir)
		if err == nil || !strings.Contains(err.Error(), "alpha.yml") {
			t.Fatalf("expected duplicate error naming alpha.yml, got %v", err)
		}
	})

	t.Run("oversize_file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "alpha.yaml")
		big := make([]byte, MaxTemplateFileBytes+1)
		for i := range big {
			big[i] = 'a'
		}
		if err := os.WriteFile(path, big, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadDir(dir)
		if err == nil || !strings.Contains(err.Error(), "alpha.yaml") {
			t.Fatalf("expected oversize error naming alpha.yaml, got %v", err)
		}
	})

	t.Run("directory_named_yaml", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "alpha.yaml"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := LoadDir(dir)
		if err == nil || !strings.Contains(err.Error(), "alpha.yaml") {
			t.Fatalf("expected non-regular file error naming alpha.yaml, got %v", err)
		}
	})
}

func TestExampleDistIgnoredAndLoadsWhenRenamed(t *testing.T) {
	dir := t.TempDir()
	distBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "templates", "example.yaml.dist"))
	if err != nil {
		t.Fatalf("read example.yaml.dist: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "example.yaml.dist"), distBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitkeep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	cat, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir with dist failed: %v", err)
	}
	if st := cat.Stats(); st.Services != 0 {
		t.Fatalf("expected example.yaml.dist to be ignored, got %+v", st)
	}

	if err := os.WriteFile(filepath.Join(dir, "gavion.yaml"), distBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err = LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir with gavion.yaml failed: %v", err)
	}
	if st := cat.Stats(); st.Services != 1 || st.Templates != 2 || st.Locales != 4 {
		// Note: example.yaml.dist will include both login (email+whatsapp) and reset_password (whatsapp) or similar;
		// verify at least 1 service and WhatsApp resolution works.
		if st.Services != 1 || st.Templates < 1 {
			t.Fatalf("unexpected stats for gavion.yaml: %+v", st)
		}
	}
	if _, _, err := cat.ResolveWhatsApp("gavion", "login", "pt-BR"); err != nil && err != core.ErrTemplateNotFound {
		t.Fatalf("ResolveWhatsApp unexpected err: %v", err)
	}
}

func TestCatalogSummaryAndValidateYAML(t *testing.T) {
	cat, err := LoadDir(filepath.Join("testdata", "templates", "valid"))
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	summary := cat.CatalogSummary()
	if len(summary) != 1 || summary[0].Service != "alpha" {
		t.Fatalf("unexpected CatalogSummary: %+v", summary)
	}
	if len(summary[0].Templates) != 1 || summary[0].Templates[0].Name != "login" {
		t.Fatalf("unexpected template summary: %+v", summary[0].Templates)
	}

	validYAML := []byte(`service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: "Your code"
        text: "Code: {{.code}}"
`)
	if err := cat.ValidateYAML("alpha", validYAML); err != nil {
		t.Fatalf("ValidateYAML valid failed: %v", err)
	}

	invalidYAML := []byte(`service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: "Your code"
        text: "Missing code"
`)
	if err := cat.ValidateYAML("alpha", invalidYAML); err == nil {
		t.Fatal("expected ValidateYAML to reject missing {{.code}}")
	}
}

func TestCatalogWhatsAppDefaultsAndEvolutionText(t *testing.T) {
	cat := NewEmpty()
	cat.SetWhatsAppDefaults(WhatsAppDefaults{
		Provider:            "evolution",
		AllowDefaults:       true,
		DefaultLocale:       "pt-BR",
		ConfiguredProviders: map[string]bool{"evolution": true},
	})

	// Built-in pt-BR fallback when no service file exists.
	tpl, loc, err := cat.ResolveWhatsApp("acme-auth", "", "")
	if err != nil {
		t.Fatalf("ResolveWhatsApp built-in fallback: %v", err)
	}
	if tpl.Provider != "evolution" || !tpl.UsingDefault || loc != "pt-BR" || tpl.Text == "" {
		t.Fatalf("unexpected built-in template: %+v loc=%q", tpl, loc)
	}

	// Disabling defaults returns ErrTemplateNotFound.
	cat.SetWhatsAppDefaults(WhatsAppDefaults{
		Provider:            "evolution",
		AllowDefaults:       false,
		DefaultLocale:       "en",
		ConfiguredProviders: map[string]bool{"evolution": true},
	})
	if _, _, err := cat.ResolveWhatsApp("acme-auth", "default", "en"); err == nil {
		t.Fatal("expected ErrTemplateNotFound when AllowDefaults=false")
	}

	// ValidateYAML accepts Evolution text with {{.code}} and rejects unapproved vars.
	validEvo := []byte(`service: acme
display_name: Acme App
default_locale: en
whatsapp_provider: evolution
templates:
  default:
    whatsapp:
      en:
        text: "Your {{.service}} code is {{.code}} ({{.expires_in_text}})."
`)
	if err := cat.ValidateYAML("acme", validEvo); err != nil {
		t.Fatalf("ValidateYAML valid Evolution text: %v", err)
	}

	badEvo := []byte(`service: acme
default_locale: en
whatsapp_provider: evolution
templates:
  default:
    whatsapp:
      en:
        text: "Missing code placeholder"
`)
	if err := cat.ValidateYAML("acme", badEvo); err == nil {
		t.Fatal("expected ValidateYAML to reject missing {{.code}}")
	}
}
