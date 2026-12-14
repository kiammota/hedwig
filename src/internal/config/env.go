package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"codegen/internal/core"
)

// EnvWarning records a deprecated CODEGEN_* environment variable usage.
type EnvWarning struct {
	OldName string
	NewName string
}

// EnvWithAlias reads newKey first, falling back to oldKey if newKey is unset/empty.
// Never includes variable values in the returned warning.
func EnvWithAlias(newKey, oldKey string) (string, []EnvWarning) {
	if v := os.Getenv(newKey); v != "" {
		return v, nil
	}
	if oldKey != "" {
		if v := os.Getenv(oldKey); v != "" {
			return v, []EnvWarning{{OldName: oldKey, NewName: newKey}}
		}
	}
	return "", nil
}

// SMTPSettings holds parsed SMTP environment variables.
type SMTPSettings struct {
	Host        string
	Port        int
	Security    string
	Username    string
	Password    string
	FromAddress string
	Timeout     time.Duration
}

// LoadSMTPFromEnv reads HEDWIG_SMTP_* (with CODEGEN_SMTP_* aliases).
func LoadSMTPFromEnv() (*SMTPSettings, []EnvWarning, error) {
	var warnings []EnvWarning
	get := func(newKey, oldKey string) string {
		v, w := EnvWithAlias(newKey, oldKey)
		warnings = append(warnings, w...)
		return v
	}

	host := strings.TrimSpace(get("HEDWIG_SMTP_HOST", "CODEGEN_SMTP_HOST"))
	if host == "" {
		return nil, warnings, nil
	}

	port := 587
	if rawPort := strings.TrimSpace(get("HEDWIG_SMTP_PORT", "CODEGEN_SMTP_PORT")); rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil || p < 1 || p > 65535 {
			return nil, warnings, errors.New("HEDWIG_SMTP_PORT must be between 1 and 65535")
		}
		port = p
	}

	security := strings.ToLower(strings.TrimSpace(get("HEDWIG_SMTP_SECURITY", "CODEGEN_SMTP_SECURITY")))
	if security == "" {
		security = "starttls"
	}
	switch security {
	case "starttls", "tls", "none":
	default:
		return nil, warnings, errors.New("HEDWIG_SMTP_SECURITY must be starttls, tls, or none")
	}

	username := get("HEDWIG_SMTP_USERNAME", "CODEGEN_SMTP_USERNAME")
	password := get("HEDWIG_SMTP_PASSWORD", "CODEGEN_SMTP_PASSWORD")
	if (username != "" || password != "") && security == "none" {
		return nil, warnings, errors.New("HEDWIG_SMTP_USERNAME and HEDWIG_SMTP_PASSWORD cannot be used with HEDWIG_SMTP_SECURITY=none")
	}
	if (username == "") != (password == "") {
		return nil, warnings, errors.New("HEDWIG_SMTP_USERNAME and HEDWIG_SMTP_PASSWORD must both be set when authenticating")
	}

	fromRaw := strings.TrimSpace(get("HEDWIG_SMTP_FROM_ADDRESS", "CODEGEN_SMTP_FROM_ADDRESS"))
	if fromRaw == "" {
		return nil, warnings, errors.New("HEDWIG_SMTP_FROM_ADDRESS is required when HEDWIG_SMTP_HOST is set")
	}
	fromAddr, err := core.ValidateEmailAddress(fromRaw)
	if err != nil {
		return nil, warnings, fmt.Errorf("HEDWIG_SMTP_FROM_ADDRESS: %w", err)
	}

	timeoutSec := 5
	if rawTimeout := strings.TrimSpace(get("HEDWIG_SMTP_TIMEOUT_SECONDS", "CODEGEN_SMTP_TIMEOUT_SECONDS")); rawTimeout != "" {
		t, err := strconv.Atoi(rawTimeout)
		if err != nil || t < 1 || t > 8 {
			return nil, warnings, errors.New("HEDWIG_SMTP_TIMEOUT_SECONDS must be between 1 and 8")
		}
		timeoutSec = t
	}

	return &SMTPSettings{
		Host:        host,
		Port:        port,
		Security:    security,
		Username:    username,
		Password:    password,
		FromAddress: fromAddr,
		Timeout:     time.Duration(timeoutSec) * time.Second,
	}, warnings, nil
}

// WhatsAppSettings holds parsed WhatsApp environment variables.
type WhatsAppSettings struct {
	AccessToken                   string
	PhoneNumberID                 string
	AppSecret                     string
	VerifyToken                   string
	WABAID                        string
	APIVersion                    string
	APIBaseURL                    string
	Timeout                       time.Duration
	AllowDefaults                 bool
	MetaDefaultTemplate           string
	MetaDefaultLanguage           string
	MetaDefaultCodeExpirationMins int
	DefaultLocale                 string
}

// SendingEnabled reports whether outbound WhatsApp sending is configured.
func (w *WhatsAppSettings) SendingEnabled() bool {
	return w != nil && w.AccessToken != "" && w.PhoneNumberID != ""
}

// WebhooksEnabled reports whether WhatsApp webhooks are configured.
func (w *WhatsAppSettings) WebhooksEnabled() bool {
	return w != nil && w.AppSecret != "" && w.VerifyToken != ""
}

// LoadWhatsAppFromEnv reads and validates HEDWIG_WHATSAPP_* environment variables.
func LoadWhatsAppFromEnv() (*WhatsAppSettings, error) {
	token := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_ACCESS_TOKEN"))
	phoneID := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_PHONE_NUMBER_ID"))
	if (token == "") != (phoneID == "") {
		return nil, errors.New("HEDWIG_WHATSAPP_ACCESS_TOKEN and HEDWIG_WHATSAPP_PHONE_NUMBER_ID must both be set together")
	}

	appSecret := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_APP_SECRET"))
	verifyToken := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_VERIFY_TOKEN"))
	if (appSecret == "") != (verifyToken == "") {
		return nil, errors.New("HEDWIG_WHATSAPP_APP_SECRET and HEDWIG_WHATSAPP_VERIFY_TOKEN must both be set together")
	}

	wabaID := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_WABA_ID"))

	apiVersion := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_API_VERSION"))
	if apiVersion == "" {
		apiVersion = "v27.0"
	}

	apiBaseURL := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_API_BASE_URL"))
	if apiBaseURL == "" {
		apiBaseURL = "https://graph.facebook.com"
	}
	u, err := url.Parse(apiBaseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("HEDWIG_WHATSAPP_API_BASE_URL must be a valid URL")
	}
	if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return nil, errors.New("HEDWIG_WHATSAPP_API_BASE_URL must use https unless the host is loopback")
	}

	timeoutSec := 5
	if rawTimeout := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_TIMEOUT_SECONDS")); rawTimeout != "" {
		t, err := strconv.Atoi(rawTimeout)
		if err != nil || t < 1 || t > 8 {
			return nil, errors.New("HEDWIG_WHATSAPP_TIMEOUT_SECONDS must be between 1 and 8")
		}
		timeoutSec = t
	}

	allowDefaults := true
	if rawAllow := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_ALLOW_DEFAULTS")); rawAllow != "" {
		b, err := strconv.ParseBool(rawAllow)
		if err != nil {
			return nil, errors.New("HEDWIG_WHATSAPP_ALLOW_DEFAULTS must be true or false")
		}
		allowDefaults = b
	}

	metaDefTmpl := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE"))
	metaDefLang := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE"))
	if metaDefLang == "" {
		metaDefLang = "en_US"
	}
	metaDefExp := 0
	if rawExp := strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_META_DEFAULT_CODE_EXPIRATION_MINUTES")); rawExp != "" {
		exp, err := strconv.Atoi(rawExp)
		if err != nil || exp < 1 {
			return nil, errors.New("HEDWIG_WHATSAPP_META_DEFAULT_CODE_EXPIRATION_MINUTES must be a positive integer")
		}
		metaDefExp = exp
	}

	defLocale := strings.TrimSpace(os.Getenv("HEDWIG_DEFAULT_LOCALE"))
	if defLocale == "" {
		defLocale = "en"
	} else if !core.LocaleTagPattern.MatchString(defLocale) {
		return nil, errors.New("HEDWIG_DEFAULT_LOCALE must be a valid locale tag")
	}

	return &WhatsAppSettings{
		AccessToken:                   token,
		PhoneNumberID:                 phoneID,
		AppSecret:                     appSecret,
		VerifyToken:                   verifyToken,
		WABAID:                        wabaID,
		APIVersion:                    apiVersion,
		APIBaseURL:                    strings.TrimRight(apiBaseURL, "/"),
		Timeout:                       time.Duration(timeoutSec) * time.Second,
		AllowDefaults:                 allowDefaults,
		MetaDefaultTemplate:           metaDefTmpl,
		MetaDefaultLanguage:           metaDefLang,
		MetaDefaultCodeExpirationMins: metaDefExp,
		DefaultLocale:                 defLocale,
	}, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ConsoleSettings holds administrator credentials for the Hedwig Web Console.
type ConsoleSettings struct {
	Username string
	Password string
}

// Enabled reports whether web console authentication is configured.
func (c *ConsoleSettings) Enabled() bool {
	return c != nil && c.Username != "" && c.Password != ""
}

// LoadConsoleFromEnv reads HEDWIG_CONSOLE_USERNAME and HEDWIG_CONSOLE_PASSWORD.
// Refuses partial configuration and never falls back to default credentials.
func LoadConsoleFromEnv() (*ConsoleSettings, error) {
	u := strings.TrimSpace(os.Getenv("HEDWIG_CONSOLE_USERNAME"))
	p := os.Getenv("HEDWIG_CONSOLE_PASSWORD")
	if u == "" && p == "" {
		return nil, nil
	}
	if u == "" || p == "" {
		return nil, errors.New("HEDWIG_CONSOLE_USERNAME and HEDWIG_CONSOLE_PASSWORD must both be set together")
	}
	return &ConsoleSettings{Username: u, Password: p}, nil
}

var evolutionInstancePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

// EvolutionSettings holds parsed Evolution API v2 environment variables.
type EvolutionSettings struct {
	URL           string
	APIKey        string
	Instance      string
	WebhookSecret string
	Timeout       time.Duration
	DelayMS       int
}

// Enabled reports whether outbound Evolution API sending is configured.
func (e *EvolutionSettings) Enabled() bool {
	return e != nil && e.URL != "" && e.APIKey != "" && e.Instance != ""
}

// WebhooksEnabled reports whether Evolution webhook authentication is configured.
func (e *EvolutionSettings) WebhooksEnabled() bool {
	return e != nil && e.WebhookSecret != ""
}

// LoadEvolutionFromEnv reads and validates HEDWIG_EVOLUTION_* environment variables.
func LoadEvolutionFromEnv() (*EvolutionSettings, error) {
	rawURL := strings.TrimSpace(os.Getenv("HEDWIG_EVOLUTION_URL"))
	apiKey := strings.TrimSpace(os.Getenv("HEDWIG_EVOLUTION_API_KEY"))
	instance := strings.TrimSpace(os.Getenv("HEDWIG_EVOLUTION_INSTANCE"))

	setCount := 0
	for _, v := range []string{rawURL, apiKey, instance} {
		if v != "" {
			setCount++
		}
	}
	if setCount > 0 && setCount < 3 {
		return nil, errors.New("HEDWIG_EVOLUTION_URL, HEDWIG_EVOLUTION_API_KEY, and HEDWIG_EVOLUTION_INSTANCE must all be set together")
	}

	var parsedURL string
	if rawURL != "" {
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, errors.New("HEDWIG_EVOLUTION_URL must be a valid URL")
		}
		if u.Scheme != "https" && (u.Scheme != "http" || !isAllowedEvolutionHTTPHost(u.Hostname())) {
			return nil, errors.New("HEDWIG_EVOLUTION_URL must use https unless the host is loopback, private IP, or single-label hostname")
		}
		parsedURL = strings.TrimRight(rawURL, "/")
	}

	if instance != "" && !evolutionInstancePattern.MatchString(instance) {
		return nil, errors.New("HEDWIG_EVOLUTION_INSTANCE must match ^[A-Za-z0-9_.-]{1,100}$")
	}

	webhookSecret := strings.TrimSpace(os.Getenv("HEDWIG_EVOLUTION_WEBHOOK_SECRET"))

	timeoutSec := 5
	if rawTimeout := strings.TrimSpace(os.Getenv("HEDWIG_EVOLUTION_TIMEOUT_SECONDS")); rawTimeout != "" {
		t, err := strconv.Atoi(rawTimeout)
		if err != nil || t < 1 || t > 8 {
			return nil, errors.New("HEDWIG_EVOLUTION_TIMEOUT_SECONDS must be between 1 and 8")
		}
		timeoutSec = t
	}

	delayMS := 0
	if rawDelay := strings.TrimSpace(os.Getenv("HEDWIG_EVOLUTION_DELAY_MS")); rawDelay != "" {
		d, err := strconv.Atoi(rawDelay)
		if err != nil || d < 0 {
			return nil, errors.New("HEDWIG_EVOLUTION_DELAY_MS must be >= 0")
		}
		delayMS = d
	}

	return &EvolutionSettings{
		URL:           parsedURL,
		APIKey:        apiKey,
		Instance:      instance,
		WebhookSecret: webhookSecret,
		Timeout:       time.Duration(timeoutSec) * time.Second,
		DelayMS:       delayMS,
	}, nil
}

func isAllowedEvolutionHTTPHost(host string) bool {
	if host == "" {
		return false
	}
	if isLoopbackHost(host) {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate()
	}
	return !strings.Contains(host, ".")
}

// ResolveWhatsAppProvider resolves the installation-default WhatsApp provider ("meta", "evolution", or "")
// and its source ("env", "auto", or "none").
func ResolveWhatsAppProvider(waCfg *WhatsAppSettings, evoCfg *EvolutionSettings) (provider, source string, err error) {
	explicit := strings.ToLower(strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_PROVIDER")))
	metaOK := waCfg != nil && waCfg.SendingEnabled()
	evoOK := evoCfg != nil && evoCfg.Enabled()

	if explicit != "" {
		switch explicit {
		case "meta":
			if !metaOK {
				return "", "env", errors.New("HEDWIG_WHATSAPP_PROVIDER=meta requires HEDWIG_WHATSAPP_ACCESS_TOKEN and HEDWIG_WHATSAPP_PHONE_NUMBER_ID")
			}
			return "meta", "env", nil
		case "evolution":
			if !evoOK {
				return "", "env", errors.New("HEDWIG_WHATSAPP_PROVIDER=evolution requires HEDWIG_EVOLUTION_URL, HEDWIG_EVOLUTION_API_KEY, and HEDWIG_EVOLUTION_INSTANCE")
			}
			return "evolution", "env", nil
		default:
			return "", "env", errors.New("HEDWIG_WHATSAPP_PROVIDER must be meta or evolution")
		}
	}

	switch {
	case metaOK && evoOK:
		return "", "", errors.New("both meta and evolution WhatsApp providers are configured; set HEDWIG_WHATSAPP_PROVIDER to meta or evolution")
	case metaOK:
		return "meta", "auto", nil
	case evoOK:
		return "evolution", "auto", nil
	default:
		return "", "none", nil
	}
}
