package config

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"hedwig/internal/core"
)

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
