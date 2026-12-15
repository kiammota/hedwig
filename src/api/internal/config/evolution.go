package config

import (
	"errors"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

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
