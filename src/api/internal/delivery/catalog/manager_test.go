package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hedwig/internal/core"
)

func TestManagerSaveReadResolveAndDeleteTemplate(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(dir, NewEmpty())
	manager.SetWhatsAppDefaults(WhatsAppDefaults{
		DefaultLocale:       "pt-BR",
		MetaDefaultLanguage: "pt_BR",
		ConfiguredProviders: map[string]bool{"meta": true, "evolution": true},
	})

	document := core.ServiceTemplateDocument{
		Service:       "alpha",
		DisplayName:   "Alpha",
		DefaultLocale: "pt-BR",
		Templates: map[string]core.MessageTemplateDocument{
			"login": {
				Variables: []string{"app_name"},
				Email: map[string]core.EmailTemplateLocaleDocument{
					"pt-BR": {
						FromName: "Alpha",
						Subject:  "Seu código de acesso",
						Text:     "Olá {{.app_name}}, seu código é {{.code}}.",
					},
				},
				WhatsApp: map[string]core.WhatsAppTemplateLocaleDocument{
					"pt-BR": {
						TemplateName:          "auth_code_pt",
						Language:              "pt_BR",
						CodeExpirationMinutes: 10,
						Text:                  "Seu código é {{.code}}.",
					},
				},
			},
		},
	}

	if err := manager.SaveTemplate("alpha", document); err != nil {
		t.Fatalf("SaveTemplate: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alpha.yaml")); err != nil {
		t.Fatalf("saved YAML file missing: %v", err)
	}

	loaded, exists, err := manager.ReadTemplate("alpha")
	if err != nil || !exists {
		t.Fatalf("ReadTemplate = exists %v, err %v", exists, err)
	}
	if loaded.DisplayName != "Alpha" || loaded.Templates["login"].Email["pt-BR"].Subject != "Seu código de acesso" {
		t.Fatalf("unexpected document: %#v", loaded)
	}

	email, locale, err := manager.ResolveEmail("alpha", "login", "pt-BR")
	if err != nil || locale != "pt-BR" {
		t.Fatalf("ResolveEmail = locale %q, err %v", locale, err)
	}
	_, subject, body, err := email.Render(map[string]string{"app_name": "Alpha", "code": "123456"})
	if err != nil || subject != "Seu código de acesso" || body != "Olá Alpha, seu código é 123456." {
		t.Fatalf("rendered email = %q / %q, err %v", subject, body, err)
	}

	wa, locale, err := manager.ResolveWhatsApp("alpha", "login", "pt-BR")
	if err != nil || locale != "pt-BR" || wa.TemplateName != "auth_code_pt" || wa.CodeExpirationMinutes != 10 {
		t.Fatalf("ResolveWhatsApp = %#v, locale %q, err %v", wa, locale, err)
	}

	if err := manager.DeleteTemplate("alpha"); err != nil {
		t.Fatalf("DeleteTemplate: %v", err)
	}
	if _, exists, err := manager.ReadTemplate("alpha"); err != nil || exists {
		t.Fatalf("ReadTemplate after delete = exists %v, err %v", exists, err)
	}
	if _, _, err := manager.ResolveEmail("alpha", "login", "pt-BR"); !errors.Is(err, core.ErrTemplateNotFound) {
		t.Fatalf("ResolveEmail after delete = %v, want ErrTemplateNotFound", err)
	}
}

func TestManagerRejectsInvalidDocumentWithoutReplacingCurrentCatalog(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(dir, NewEmpty())
	manager.SetWhatsAppDefaults(WhatsAppDefaults{ConfiguredProviders: map[string]bool{"meta": true}})

	valid := core.ServiceTemplateDocument{
		Service:       "alpha",
		DefaultLocale: "en",
		Templates: map[string]core.MessageTemplateDocument{
			"login": {Email: map[string]core.EmailTemplateLocaleDocument{
				"en": {FromName: "Alpha", Subject: "Code", Text: "Code: {{.code}}"},
			}},
		},
	}
	if err := manager.SaveTemplate("alpha", valid); err != nil {
		t.Fatalf("SaveTemplate valid: %v", err)
	}

	invalid := valid
	invalid.Templates = map[string]core.MessageTemplateDocument{
		"login": {Email: map[string]core.EmailTemplateLocaleDocument{
			"en": {FromName: "Alpha", Subject: "Code", Text: "No code placeholder"},
		}},
	}
	if err := manager.SaveTemplate("alpha", invalid); err == nil {
		t.Fatal("SaveTemplate accepted an invalid message body")
	}
	if _, _, err := manager.ResolveEmail("alpha", "login", "en"); err != nil {
		t.Fatalf("invalid save replaced active catalog: %v", err)
	}
}
