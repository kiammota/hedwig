package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreateConfigGeneratesDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "hedwig.toml")

	cfg, created, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate error: %v", err)
	}
	if !created {
		t.Fatal("expected created = true for missing file")
	}
	if cfg != Default() {
		t.Fatalf("got %+v, want %+v", cfg, Default())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated file: %v", err)
	}
	if !strings.Contains(string(raw), "[limits]") {
		t.Fatalf("unexpected generated TOML:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "send_cooldown_seconds = 60") || !strings.Contains(string(raw), "send_max_per_recipient_per_hour = 5") {
		t.Fatalf("missing delivery limits in generated TOML:\n%s", string(raw))
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(StripTOMLComment(line))
		key, _, ok := strings.Cut(line, "=")
		if ok && (strings.TrimSpace(key) == "port" || strings.TrimSpace(key) == "addr" || strings.TrimSpace(key) == "address") {
			t.Fatalf("network binding must not be configured in TOML:\n%s", string(raw))
		}
	}

	// Second load should read existing file without recreating.
	cfg2, created2, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("second load error: %v", err)
	}
	if created2 {
		t.Fatal("expected created = false on second load")
	}
	if cfg2 != cfg {
		t.Fatalf("got %+v, want %+v", cfg2, cfg)
	}
}

func TestParseCustomTOMLAndOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hedwig.toml")
	content := `
# Custom limits
[limits]
max_digits = 64 # inline comment
min_digits = 4
max_owner_length = 2_048
max_attempts = 3
default_expiration_seconds = 120
max_expiration_seconds = 86_400
send_cooldown_seconds = 30
send_max_per_recipient_per_hour = 10
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, created, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate error: %v", err)
	}
	if created {
		t.Fatal("expected created = false")
	}
	if cfg.Limits.MaxDigits != 64 ||
		cfg.Limits.MinDigits != 4 ||
		cfg.Limits.MaxOwnerLength != 2048 ||
		cfg.Limits.MaxAttempts != 3 ||
		cfg.Limits.DefaultExpirationSeconds != 120 ||
		cfg.Limits.MaxExpirationSeconds != 86400 ||
		cfg.Limits.MaxBodyBytes != Default().Limits.MaxBodyBytes ||
		cfg.Limits.SendCooldownSeconds != 30 ||
		cfg.Limits.SendMaxPerRecipientPerHour != 10 {
		t.Fatalf("unexpected limits: %+v", cfg.Limits)
	}
}

func TestOldConfigWithoutDeliveryLimitsUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hedwig.toml")
	content := `
[limits]
max_digits = 32
min_digits = 6
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, created, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate error: %v", err)
	}
	if created {
		t.Fatal("expected created = false")
	}
	if cfg.Limits.SendCooldownSeconds != 60 || cfg.Limits.SendMaxPerRecipientPerHour != 5 {
		t.Fatalf("expected default delivery limits, got %+v", cfg.Limits)
	}
}

func TestInvalidTOMLRejected(t *testing.T) {
	cases := []string{
		"[server]\nport = 3060\n",
		"[limits]\nport = 3060\n",
		"[limits]\nmax_digits = 0\n",
		"[limits]\nmin_digits = 0\n",
		"[limits]\nmax_digits = 5\nmin_digits = 6\n",
		"[limits]\nmax_attempts = 0\n",
		"[limits]\ndefault_expiration_seconds = 500\nmax_expiration_seconds = 100\n",
		"[limits]\nmax_digits = abc\n",
		"[limits]\nsend_cooldown_seconds = 0\n",
		"[limits]\nsend_max_per_recipient_per_hour = 0\n",
	}
	for _, body := range cases {
		dir := t.TempDir()
		path := filepath.Join(dir, "hedwig.toml")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOrCreate(path); err == nil {
			t.Fatalf("expected error for TOML:\n%s", body)
		}
	}
}

func TestResolveConfigPathEnvOverride(t *testing.T) {
	t.Setenv("HEDWIG_CONFIG", "")
	t.Setenv("CODEGEN_CONFIG", "/tmp/custom-codegen.toml")
	res, warnings, err := ResolveConfigPath()
	if err != nil {
		t.Fatalf("ResolveConfigPath error: %v", err)
	}
	if res.Path != "/tmp/custom-codegen.toml" || res.Source != "env" {
		t.Fatalf("got %+v, want /tmp/custom-codegen.toml (env)", res)
	}
	if len(warnings) != 1 || warnings[0].OldName != "CODEGEN_CONFIG" || warnings[0].NewName != "HEDWIG_CONFIG" {
		t.Fatalf("expected deprecation warning, got %+v", warnings)
	}

	t.Setenv("HEDWIG_CONFIG", "/tmp/custom-hedwig.toml")
	res, warnings, err = ResolveConfigPath()
	if err != nil {
		t.Fatalf("ResolveConfigPath error: %v", err)
	}
	if res.Path != "/tmp/custom-hedwig.toml" || len(warnings) != 0 {
		t.Fatalf("HEDWIG_CONFIG must win without warning: %+v %+v", res, warnings)
	}
}

func TestResolveConfigPathLegacyFallback(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("AppData", xdg)
	t.Setenv("HEDWIG_CONFIG", "")
	t.Setenv("CODEGEN_CONFIG", "")

	// When neither exists, resolves to <UserConfigDir>/hedwig/hedwig.toml
	res, _, err := ResolveConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "default" || !strings.HasSuffix(res.Path, filepath.Join("hedwig", "hedwig.toml")) {
		t.Fatalf("unexpected default path: %+v", res)
	}

	// When only legacy codegen.toml exists, falls back to legacy without moving it.
	legacy := filepath.Join(filepath.Dir(filepath.Dir(res.Path)), "codegen.toml")
	if err := os.WriteFile(legacy, []byte("[limits]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, _, err := ResolveConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if res2.Source != "legacy" || res2.Path != legacy || res2.NewPath != res.Path {
		t.Fatalf("expected legacy fallback, got %+v", res2)
	}
}

func TestLoadWhatsAppFromEnvValidation(t *testing.T) {
	clear := func() {
		for _, k := range []string{
			"HEDWIG_WHATSAPP_ACCESS_TOKEN",
			"HEDWIG_WHATSAPP_PHONE_NUMBER_ID",
			"HEDWIG_WHATSAPP_APP_SECRET",
			"HEDWIG_WHATSAPP_VERIFY_TOKEN",
			"HEDWIG_WHATSAPP_API_BASE_URL",
			"HEDWIG_WHATSAPP_TIMEOUT_SECONDS",
		} {
			t.Setenv(k, "")
		}
	}

	clear()
	cfg, err := LoadWhatsAppFromEnv()
	if err != nil || cfg.SendingEnabled() || cfg.WebhooksEnabled() {
		t.Fatalf("empty env = %+v, %v", cfg, err)
	}

	// Half-set token
	clear()
	t.Setenv("HEDWIG_WHATSAPP_ACCESS_TOKEN", "tok")
	if _, err := LoadWhatsAppFromEnv(); err == nil {
		t.Fatal("expected error for half-set token")
	}

	// Half-set webhook
	clear()
	t.Setenv("HEDWIG_WHATSAPP_APP_SECRET", "sec")
	if _, err := LoadWhatsAppFromEnv(); err == nil {
		t.Fatal("expected error for half-set webhook")
	}

	// Non-https non-loopback rejected
	clear()
	t.Setenv("HEDWIG_WHATSAPP_API_BASE_URL", "http://example.com")
	if _, err := LoadWhatsAppFromEnv(); err == nil {
		t.Fatal("expected error for non-https non-loopback base URL")
	}

	// Loopback http allowed
	clear()
	t.Setenv("HEDWIG_WHATSAPP_API_BASE_URL", "http://127.0.0.1:8080")
	if _, err := LoadWhatsAppFromEnv(); err != nil {
		t.Fatalf("loopback http should be allowed: %v", err)
	}

	// Timeout > 8 rejected
	clear()
	t.Setenv("HEDWIG_WHATSAPP_TIMEOUT_SECONDS", "9")
	if _, err := LoadWhatsAppFromEnv(); err == nil {
		t.Fatal("expected error for timeout > 8")
	}
}

func TestLoadConsoleFromEnv(t *testing.T) {
	t.Setenv("HEDWIG_CONSOLE_USERNAME", "")
	t.Setenv("HEDWIG_CONSOLE_PASSWORD", "")

	cfg, err := LoadConsoleFromEnv()
	if err != nil {
		t.Fatalf("unset console env should not error: %v", err)
	}
	if cfg != nil {
		t.Fatalf("expected nil ConsoleSettings when unset, got %+v", cfg)
	}

	t.Setenv("HEDWIG_CONSOLE_USERNAME", "admin")
	if _, err := LoadConsoleFromEnv(); err == nil {
		t.Fatal("expected error when only HEDWIG_CONSOLE_USERNAME is set")
	}

	t.Setenv("HEDWIG_CONSOLE_USERNAME", "")
	t.Setenv("HEDWIG_CONSOLE_PASSWORD", "secret")
	if _, err := LoadConsoleFromEnv(); err == nil {
		t.Fatal("expected error when only HEDWIG_CONSOLE_PASSWORD is set")
	}

	t.Setenv("HEDWIG_CONSOLE_USERNAME", "admin")
	t.Setenv("HEDWIG_CONSOLE_PASSWORD", "secret")
	cfg, err = LoadConsoleFromEnv()
	if err != nil {
		t.Fatalf("valid console env failed: %v", err)
	}
	if cfg == nil || cfg.Username != "admin" || cfg.Password != "secret" {
		t.Fatalf("unexpected ConsoleSettings: %+v", cfg)
	}
}

func TestLoadEvolutionAndProviderResolution(t *testing.T) {
	for _, k := range []string{
		"HEDWIG_EVOLUTION_URL",
		"HEDWIG_EVOLUTION_API_KEY",
		"HEDWIG_EVOLUTION_INSTANCE",
		"HEDWIG_EVOLUTION_WEBHOOK_SECRET",
		"HEDWIG_EVOLUTION_TIMEOUT_SECONDS",
		"HEDWIG_EVOLUTION_DELAY_MS",
		"HEDWIG_WHATSAPP_PROVIDER",
		"HEDWIG_WHATSAPP_ACCESS_TOKEN",
		"HEDWIG_WHATSAPP_PHONE_NUMBER_ID",
		"HEDWIG_WHATSAPP_ALLOW_DEFAULTS",
		"HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE",
		"HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE",
		"HEDWIG_WHATSAPP_DEFAULT_LOCALE",
	} {
		t.Setenv(k, "")
	}

	// Partial Evolution env must fail.
	t.Setenv("HEDWIG_EVOLUTION_URL", "https://evo.example.com")
	if _, err := LoadEvolutionFromEnv(); err == nil {
		t.Fatal("expected error when Evolution env is partial")
	}

	// Public HTTP Evolution URL must fail.
	t.Setenv("HEDWIG_EVOLUTION_URL", "http://evo.example.com")
	t.Setenv("HEDWIG_EVOLUTION_API_KEY", "inst-key")
	t.Setenv("HEDWIG_EVOLUTION_INSTANCE", "hedwig-dev")
	if _, err := LoadEvolutionFromEnv(); err == nil {
		t.Fatal("expected error for public http:// Evolution URL")
	}

	// Private/single-label HTTP URL is allowed.
	t.Setenv("HEDWIG_EVOLUTION_URL", "http://fakeevolution:8089")
	evoCfg, err := LoadEvolutionFromEnv()
	if err != nil {
		t.Fatalf("LoadEvolutionFromEnv single-label http: %v", err)
	}
	if !evoCfg.Enabled() {
		t.Fatal("expected evoCfg.Enabled() == true")
	}

	waCfg, err := LoadWhatsAppFromEnv()
	if err != nil {
		t.Fatalf("LoadWhatsAppFromEnv: %v", err)
	}
	if !waCfg.AllowDefaults || waCfg.DefaultLocale != "en" {
		t.Fatalf("unexpected WhatsApp defaults: %+v", waCfg)
	}

	// Only Evolution configured -> auto evolution.
	prov, src, err := ResolveWhatsAppProvider(waCfg, evoCfg)
	if err != nil || prov != "evolution" || src != "auto" {
		t.Fatalf("ResolveWhatsAppProvider = (%q, %q, %v)", prov, src, err)
	}

	// Both configured without HEDWIG_WHATSAPP_PROVIDER -> error.
	t.Setenv("HEDWIG_WHATSAPP_ACCESS_TOKEN", "tok")
	t.Setenv("HEDWIG_WHATSAPP_PHONE_NUMBER_ID", "123")
	waCfg, err = LoadWhatsAppFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveWhatsAppProvider(waCfg, evoCfg); err == nil {
		t.Fatal("expected error when both providers configured without HEDWIG_WHATSAPP_PROVIDER")
	}

	// Explicit HEDWIG_WHATSAPP_PROVIDER=meta resolves cleanly.
	t.Setenv("HEDWIG_WHATSAPP_PROVIDER", "meta")
	prov, src, err = ResolveWhatsAppProvider(waCfg, evoCfg)
	if err != nil || prov != "meta" || src != "env" {
		t.Fatalf("ResolveWhatsAppProvider explicit = (%q, %q, %v)", prov, src, err)
	}
}
