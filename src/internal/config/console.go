package config

import (
	"errors"
	"os"
	"strings"
)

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
