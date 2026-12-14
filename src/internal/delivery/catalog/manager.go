package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"hedwig/internal/core"
)

// Manager keeps immutable catalog snapshots and persists editable service documents.
// Readers never observe a partially loaded catalog while an administrator saves a file.
type Manager struct {
	mu       sync.RWMutex
	dir      string
	current  *Catalog
	defaults WhatsAppDefaults
}

func NewManager(dir string, initial *Catalog) *Manager {
	if initial == nil {
		initial = NewEmpty()
	}
	return &Manager{dir: strings.TrimSpace(dir), current: initial, defaults: initial.defaults}
}

func (m *Manager) SetWhatsAppDefaults(defaults WhatsAppDefaults) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if defaults.DefaultLocale == "" {
		defaults.DefaultLocale = "en"
	}
	if defaults.MetaDefaultLanguage == "" {
		defaults.MetaDefaultLanguage = "en_US"
	}
	m.defaults = defaults
	m.current.SetWhatsAppDefaults(defaults)
}

func (m *Manager) snapshot() *Catalog {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

func (m *Manager) ResolveEmail(service, name, locale string) (core.EmailTemplate, string, error) {
	return m.snapshot().ResolveEmail(service, name, locale)
}

func (m *Manager) ResolveWhatsApp(service, name, locale string) (core.WhatsAppTemplate, string, error) {
	return m.snapshot().ResolveWhatsApp(service, name, locale)
}

func (m *Manager) CatalogSummary() []core.ServiceTemplateSummary {
	return m.snapshot().CatalogSummary()
}

func (m *Manager) ValidateYAML(service string, raw []byte) error {
	if !core.ServiceNamePattern.MatchString(service) {
		return fmt.Errorf("invalid service slug %q", service)
	}
	parsed, err := parseTemplateYAML(service+".yaml", service, raw)
	if err != nil {
		return err
	}
	m.mu.RLock()
	defaults := m.defaults
	m.mu.RUnlock()
	if parsed.whatsappProvider != "" && len(defaults.ConfiguredProviders) > 0 && !defaults.ConfiguredProviders[parsed.whatsappProvider] {
		return fmt.Errorf("service %q selects whatsapp_provider=%q which is not configured", service, parsed.whatsappProvider)
	}
	return nil
}

func (m *Manager) ValidateConfiguredProviders() error {
	return m.snapshot().ValidateConfiguredProviders()
}

func (m *Manager) ReadTemplate(service string) (core.ServiceTemplateDocument, bool, error) {
	if !core.ServiceNamePattern.MatchString(service) {
		return core.ServiceTemplateDocument{}, false, fmt.Errorf("invalid service slug %q", service)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	path, exists, err := m.serviceFilePath(m.dir, service)
	if err != nil || !exists {
		return core.ServiceTemplateDocument{}, exists, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return core.ServiceTemplateDocument{}, false, err
	}
	if !info.Mode().IsRegular() {
		return core.ServiceTemplateDocument{}, false, fmt.Errorf("template path %q must be a regular file", path)
	}
	if info.Size() > MaxTemplateFileBytes {
		return core.ServiceTemplateDocument{}, false, fmt.Errorf("template file exceeds maximum size of %d bytes", MaxTemplateFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return core.ServiceTemplateDocument{}, false, err
	}
	parsed, err := parseTemplateYAML(path, service, data)
	if err != nil {
		return core.ServiceTemplateDocument{}, false, err
	}
	if parsed.whatsappProvider != "" && len(m.defaults.ConfiguredProviders) > 0 && !m.defaults.ConfiguredProviders[parsed.whatsappProvider] {
		return core.ServiceTemplateDocument{}, false, fmt.Errorf("service %q selects whatsapp_provider=%q which is not configured", service, parsed.whatsappProvider)
	}
	var document core.ServiceTemplateDocument
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&document); err != nil {
		return core.ServiceTemplateDocument{}, false, fmt.Errorf("decode template %q: %w", path, err)
	}
	if document.Service != service {
		return core.ServiceTemplateDocument{}, false, fmt.Errorf("template service %q does not match requested service %q", document.Service, service)
	}
	return document, true, nil
}

func (m *Manager) SaveTemplate(service string, document core.ServiceTemplateDocument) error {
	if !core.ServiceNamePattern.MatchString(service) {
		return &core.ValidationError{Message: "invalid service slug"}
	}
	if document.Service != "" && document.Service != service {
		return &core.ValidationError{Message: "document service does not match the selected service"}
	}
	document.Service = service
	if document.Templates == nil {
		document.Templates = map[string]core.MessageTemplateDocument{}
	}
	data, err := yaml.Marshal(document)
	if err != nil {
		return fmt.Errorf("encode template document: %w", err)
	}
	if err := m.ValidateYAML(service, data); err != nil {
		return &core.ValidationError{Message: err.Error()}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dir == "" {
		return errors.New("template directory is not configured")
	}
	if err := os.MkdirAll(m.dir, 0o750); err != nil {
		return fmt.Errorf("create template directory: %w", err)
	}
	target, hadFile, err := serviceFilePath(m.dir, service)
	if err != nil {
		return err
	}
	var previous []byte
	if hadFile {
		info, statErr := os.Lstat(target)
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("template path %q must be a regular file", target)
		}
		if info.Size() > MaxTemplateFileBytes {
			return fmt.Errorf("template file exceeds maximum size of %d bytes", MaxTemplateFileBytes)
		}
		previous, err = os.ReadFile(target)
		if err != nil {
			return err
		}
	}
	if err := writeTemplateAtomically(target, data); err != nil {
		return err
	}
	if !strings.HasSuffix(target, ".yaml") {
		canonical := filepath.Join(m.dir, service+".yaml")
		if err := os.Rename(target, canonical); err != nil {
			_ = restoreTemplate(target, previous, hadFile)
			return fmt.Errorf("normalize template filename: %w", err)
		}
	}
	if err := m.reloadLocked(); err != nil {
		canonical := filepath.Join(m.dir, service+".yaml")
		_ = restoreTemplate(canonical, previous, hadFile)
		return fmt.Errorf("reload template catalog: %w", err)
	}
	return nil
}

func (m *Manager) DeleteTemplate(service string) error {
	if !core.ServiceNamePattern.MatchString(service) {
		return &core.ValidationError{Message: "invalid service slug"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dir == "" {
		return errors.New("template directory is not configured")
	}
	path, exists, err := serviceFilePath(m.dir, service)
	if err != nil {
		return err
	}
	if !exists {
		return os.ErrNotExist
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("template path %q must be a regular file", path)
	}
	if info.Size() > MaxTemplateFileBytes {
		return fmt.Errorf("template file exceeds maximum size of %d bytes", MaxTemplateFileBytes)
	}
	previous, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if err := m.reloadLocked(); err != nil {
		_ = writeTemplateAtomically(path, previous)
		return fmt.Errorf("reload template catalog: %w", err)
	}
	return nil
}

func (m *Manager) reloadLocked() error {
	next, err := LoadDir(m.dir)
	if err != nil {
		return err
	}
	next.SetWhatsAppDefaults(m.defaults)
	if err := next.ValidateConfiguredProviders(); err != nil {
		return err
	}
	m.current = next
	return nil
}

func (m *Manager) serviceFilePath(dir, service string) (string, bool, error) {
	return serviceFilePath(dir, service)
}

func serviceFilePath(dir, service string) (string, bool, error) {
	if strings.TrimSpace(dir) == "" {
		return "", false, errors.New("template directory is not configured")
	}
	yamlPath := filepath.Join(dir, service+".yaml")
	ymlPath := filepath.Join(dir, service+".yml")
	_, yamlErr := os.Lstat(yamlPath)
	_, ymlErr := os.Lstat(ymlPath)
	yamlExists := yamlErr == nil
	ymlExists := ymlErr == nil
	if yamlExists && ymlExists {
		return "", false, fmt.Errorf("both %s and %s exist", yamlPath, ymlPath)
	}
	if yamlErr != nil && !errors.Is(yamlErr, os.ErrNotExist) {
		return "", false, yamlErr
	}
	if ymlErr != nil && !errors.Is(ymlErr, os.ErrNotExist) {
		return "", false, ymlErr
	}
	if ymlExists {
		return ymlPath, true, nil
	}
	return yamlPath, yamlExists, nil
}

func writeTemplateAtomically(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".hedwig-template-*")
	if err != nil {
		return fmt.Errorf("create temporary template: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary template: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary template: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary template: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace template file: %w", err)
	}
	cleanup = false
	return nil
}

func restoreTemplate(path string, previous []byte, existed bool) error {
	if !existed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeTemplateAtomically(path, previous)
}
