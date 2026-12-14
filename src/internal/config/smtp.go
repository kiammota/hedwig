package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"hedwig/internal/core"
)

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

// LoadSMTPFromEnv reads HEDWIG_SMTP_* environment variables.
func LoadSMTPFromEnv() (*SMTPSettings, error) {
	host := strings.TrimSpace(os.Getenv("HEDWIG_SMTP_HOST"))
	if host == "" {
		return nil, nil
	}

	port := 587
	if rawPort := strings.TrimSpace(os.Getenv("HEDWIG_SMTP_PORT")); rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil || p < 1 || p > 65535 {
			return nil, errors.New("HEDWIG_SMTP_PORT must be between 1 and 65535")
		}
		port = p
	}

	security := strings.ToLower(strings.TrimSpace(os.Getenv("HEDWIG_SMTP_SECURITY")))
	if security == "" {
		security = "starttls"
	}
	switch security {
	case "starttls", "tls", "none":
	default:
		return nil, errors.New("HEDWIG_SMTP_SECURITY must be starttls, tls, or none")
	}

	username := os.Getenv("HEDWIG_SMTP_USERNAME")
	password := os.Getenv("HEDWIG_SMTP_PASSWORD")
	if (username != "" || password != "") && security == "none" {
		return nil, errors.New("HEDWIG_SMTP_USERNAME and HEDWIG_SMTP_PASSWORD cannot be used with HEDWIG_SMTP_SECURITY=none")
	}
	if (username == "") != (password == "") {
		return nil, errors.New("HEDWIG_SMTP_USERNAME and HEDWIG_SMTP_PASSWORD must both be set when authenticating")
	}

	fromRaw := strings.TrimSpace(os.Getenv("HEDWIG_SMTP_FROM_ADDRESS"))
	if fromRaw == "" {
		return nil, errors.New("HEDWIG_SMTP_FROM_ADDRESS is required when HEDWIG_SMTP_HOST is set")
	}
	fromAddr, err := core.ValidateEmailAddress(fromRaw)
	if err != nil {
		return nil, fmt.Errorf("HEDWIG_SMTP_FROM_ADDRESS: %w", err)
	}

	timeoutSec := 5
	if rawTimeout := strings.TrimSpace(os.Getenv("HEDWIG_SMTP_TIMEOUT_SECONDS")); rawTimeout != "" {
		t, err := strconv.Atoi(rawTimeout)
		if err != nil || t < 1 || t > 8 {
			return nil, errors.New("HEDWIG_SMTP_TIMEOUT_SECONDS must be between 1 and 8")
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
	}, nil
}
