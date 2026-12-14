package config

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"codegen/internal/core"
)

// Config represents the contents of hedwig.toml.
type Config struct {
	Limits core.Limits
}

// Default returns the default Config.
func Default() Config {
	return Config{Limits: core.DefaultLimits()}
}

// Validate checks all operational limits.
func (c Config) Validate() error {
	l := c.Limits
	if l.MaxDigits < 1 {
		return errors.New("limits.max_digits must be >= 1")
	}
	if l.MinDigits < 1 || l.MinDigits > l.MaxDigits {
		return errors.New("limits.min_digits must be between 1 and limits.max_digits")
	}
	if l.MaxOwnerLength < 1 {
		return errors.New("limits.max_owner_length must be >= 1")
	}
	if l.MaxAttempts < 1 {
		return errors.New("limits.max_attempts must be >= 1")
	}
	if l.DefaultExpirationSeconds < 1 {
		return errors.New("limits.default_expiration_seconds must be >= 1")
	}
	if l.MaxExpirationSeconds < l.DefaultExpirationSeconds {
		return errors.New("limits.max_expiration_seconds must be >= limits.default_expiration_seconds")
	}
	if l.MaxBodyBytes < 64 {
		return errors.New("limits.max_body_bytes must be >= 64")
	}
	if l.SendCooldownSeconds < 1 {
		return errors.New("limits.send_cooldown_seconds must be >= 1")
	}
	if l.SendMaxPerRecipientPerHour < 1 {
		return errors.New("limits.send_max_per_recipient_per_hour must be >= 1")
	}
	if l.EvolutionMaxPerMinute < 1 || l.EvolutionMaxPerMinute > 600 {
		return errors.New("limits.evolution_max_per_minute must be between 1 and 600")
	}
	return nil
}

// ResolvedPath describes a resolved file or directory path and its origin.
type ResolvedPath struct {
	Path    string
	Source  string // "env", "default", "legacy"
	NewPath string // populated when Source == "legacy"
}

// ResolveConfigPath resolves the TOML configuration path using HEDWIG_CONFIG (or deprecated CODEGEN_CONFIG),
// falling back to <UserConfigDir>/hedwig/hedwig.toml or legacy <UserConfigDir>/codegen.toml if it exists.
func ResolveConfigPath() (ResolvedPath, []EnvWarning, error) {
	p, warnings := EnvWithAlias("HEDWIG_CONFIG", "CODEGEN_CONFIG")
	if p = strings.TrimSpace(p); p != "" {
		return ResolvedPath{Path: p, Source: "env"}, warnings, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ResolvedPath{}, warnings, fmt.Errorf("resolve user config dir: %w", err)
	}
	newPath := filepath.Join(dir, "hedwig", "hedwig.toml")
	if _, err := os.Stat(newPath); err == nil {
		return ResolvedPath{Path: newPath, Source: "default"}, warnings, nil
	}
	legacyPath := filepath.Join(dir, "codegen.toml")
	if _, err := os.Stat(legacyPath); err == nil {
		return ResolvedPath{Path: legacyPath, Source: "legacy", NewPath: newPath}, warnings, nil
	}
	return ResolvedPath{Path: newPath, Source: "default"}, warnings, nil
}

// ResolveTemplatesDir resolves HEDWIG_TEMPLATES_DIR (or deprecated CODEGEN_TEMPLATES_DIR) or <UserConfigDir>/hedwig/templates.
// If overrideFlag is non-empty, it takes precedence as "flag".
func ResolveTemplatesDir(overrideFlag string) (res ResolvedPath, exists bool, warnings []EnvWarning, userDirErr error) {
	if p := strings.TrimSpace(overrideFlag); p != "" {
		return ResolvedPath{Path: p, Source: "flag"}, dirExists(p), nil, nil
	}
	p, warnings := EnvWithAlias("HEDWIG_TEMPLATES_DIR", "CODEGEN_TEMPLATES_DIR")
	if p = strings.TrimSpace(p); p != "" {
		return ResolvedPath{Path: p, Source: "env"}, dirExists(p), warnings, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ResolvedPath{Source: "default"}, false, warnings, fmt.Errorf("resolve user config dir: %w", err)
	}
	def := filepath.Join(dir, "hedwig", "templates")
	return ResolvedPath{Path: def, Source: "default"}, dirExists(def), warnings, nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// LoadReadOnly reads and validates the TOML config at path without creating it if missing.
func LoadReadOnly(path string) (cfg Config, exists bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), false, nil
		}
		return Config{}, false, fmt.Errorf("read config %q: %w", path, err)
	}
	cfg, err = ParseTOML(data)
	if err != nil {
		return Config{}, true, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, true, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, true, nil
}

// LoadOrCreate reads the TOML config at path, or auto-generates it with defaults if missing.
func LoadOrCreate(path string) (cfg Config, created bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return Config{}, false, fmt.Errorf("read config %q: %w", path, err)
		}
		cfg = Default()
		if err := writeDefaultConfig(path, cfg); err != nil {
			return Config{}, false, err
		}
		return cfg, true, nil
	}

	cfg, err = ParseTOML(data)
	if err != nil {
		return Config{}, false, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, false, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, false, nil
}

func writeDefaultConfig(path string, cfg Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}

	content := RenderTOML(cfg)
	tmp, err := os.CreateTemp(dir, ".hedwig.toml.*")
	if err != nil {
		return fmt.Errorf("create temp config in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp config %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("save config %q: %w", path, err)
	}
	cleanup = false
	return nil
}

// RenderTOML renders Config into the canonical hedwig.toml format.
func RenderTOML(cfg Config) string {
	l := cfg.Limits
	return fmt.Sprintf(`# Hedwig configuration (auto-generated)
# Only operational limits belong here. HTTP bind address uses HEDWIG_ADDR.

[limits]
max_digits = %d
min_digits = %d
max_owner_length = %d
max_attempts = %d
default_expiration_seconds = %d
max_expiration_seconds = %d
max_body_bytes = %d
send_cooldown_seconds = %d
send_max_per_recipient_per_hour = %d
evolution_max_per_minute = %d
`,
		l.MaxDigits,
		l.MinDigits,
		l.MaxOwnerLength,
		l.MaxAttempts,
		l.DefaultExpirationSeconds,
		l.MaxExpirationSeconds,
		l.MaxBodyBytes,
		l.SendCooldownSeconds,
		l.SendMaxPerRecipientPerHour,
		l.EvolutionMaxPerMinute,
	)
}

// ParseTOML parses the [limits] TOML configuration.
func ParseTOML(data []byte) (Config, error) {
	cfg := Default()
	scanner := bufio.NewScanner(bytes.NewReader(data))
	section := ""
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := StripTOMLComment(scanner.Text())
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			if sec != "limits" {
				return Config{}, fmt.Errorf("line %d: unknown section [%s] (only [limits] is supported)", lineNum, sec)
			}
			section = sec
			continue
		}

		if section != "" && section != "limits" {
			return Config{}, fmt.Errorf("line %d: unexpected section %q", lineNum, section)
		}

		key, rawVal, ok := strings.Cut(line, "=")
		if !ok {
			return Config{}, fmt.Errorf("line %d: expected key = value", lineNum)
		}
		key = strings.TrimSpace(key)
		rawVal = strings.TrimSpace(rawVal)
		if key == "" || rawVal == "" {
			return Config{}, fmt.Errorf("line %d: empty key or value", lineNum)
		}

		val, err := parseTOMLInt(rawVal)
		if err != nil {
			return Config{}, fmt.Errorf("line %d: %s: %w", lineNum, key, err)
		}

		switch key {
		case "max_digits":
			cfg.Limits.MaxDigits = int(val)
		case "min_digits":
			cfg.Limits.MinDigits = int(val)
		case "max_owner_length":
			cfg.Limits.MaxOwnerLength = int(val)
		case "max_attempts":
			cfg.Limits.MaxAttempts = int(val)
		case "default_expiration_seconds":
			cfg.Limits.DefaultExpirationSeconds = int(val)
		case "max_expiration_seconds":
			cfg.Limits.MaxExpirationSeconds = int(val)
		case "max_body_bytes":
			cfg.Limits.MaxBodyBytes = val
		case "send_cooldown_seconds":
			cfg.Limits.SendCooldownSeconds = int(val)
		case "send_max_per_recipient_per_hour":
			cfg.Limits.SendMaxPerRecipientPerHour = int(val)
		case "evolution_max_per_minute":
			cfg.Limits.EvolutionMaxPerMinute = int(val)
		default:
			return Config{}, fmt.Errorf("line %d: unknown key %q", lineNum, key)
		}
	}

	if err := scanner.Err(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// StripTOMLComment removes any # comment from a TOML line.
func StripTOMLComment(line string) string {
	if idx := strings.IndexByte(line, '#'); idx >= 0 {
		return line[:idx]
	}
	return line
}

func parseTOMLInt(raw string) (int64, error) {
	cleaned := strings.ReplaceAll(raw, "_", "")
	return strconv.ParseInt(cleaned, 10, 64)
}
