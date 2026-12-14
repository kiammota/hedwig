//go:build live

package whatsapp

import (
	"context"
	"os"
	"testing"
	"time"

	"codegen/internal/core"
)

// Live test against Meta's real WhatsApp Cloud API.
// Run with: go test -tags=live ./internal/delivery/whatsapp -run TestWhatsAppLiveSend
// Requires: HEDWIG_TEST_WHATSAPP_LIVE=1, HEDWIG_WHATSAPP_ACCESS_TOKEN,
// HEDWIG_WHATSAPP_PHONE_NUMBER_ID, HEDWIG_TEST_WHATSAPP_TO,
// HEDWIG_TEST_WHATSAPP_TEMPLATE, HEDWIG_TEST_WHATSAPP_LANGUAGE.
func TestWhatsAppLiveSend(t *testing.T) {
	if os.Getenv("HEDWIG_TEST_WHATSAPP_LIVE") != "1" {
		t.Skip("HEDWIG_TEST_WHATSAPP_LIVE != 1")
	}
	token := os.Getenv("HEDWIG_WHATSAPP_ACCESS_TOKEN")
	phoneID := os.Getenv("HEDWIG_WHATSAPP_PHONE_NUMBER_ID")
	to := os.Getenv("HEDWIG_TEST_WHATSAPP_TO")
	tmpl := os.Getenv("HEDWIG_TEST_WHATSAPP_TEMPLATE")
	lang := os.Getenv("HEDWIG_TEST_WHATSAPP_LANGUAGE")
	if token == "" || phoneID == "" || to == "" || tmpl == "" || lang == "" {
		t.Fatal("missing required HEDWIG_WHATSAPP_* or HEDWIG_TEST_WHATSAPP_* environment variables")
	}

	version := os.Getenv("HEDWIG_WHATSAPP_API_VERSION")
	if version == "" {
		version = "v27.0"
	}
	sender, err := NewSender(&Config{
		AccessToken:   token,
		PhoneNumberID: phoneID,
		APIVersion:    version,
		APIBaseURL:    "https://graph.facebook.com",
		Timeout:       8 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := sender.Send(context.Background(), core.SendRequest{
		To:           to,
		Code:         "123456",
		TemplateName: tmpl,
		Language:     lang,
	})
	if err != nil {
		t.Fatalf("live WhatsApp send failed: %v", err)
	}
	if res.ProviderMessageID == "" {
		t.Fatal("expected non-empty wamid")
	}
	t.Logf("live send accepted: wamid=%s", res.ProviderMessageID)
}
