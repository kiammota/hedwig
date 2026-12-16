package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"hedwig/internal/core"
)

// Store is a thread-safe in-memory implementation of core.Store for unit tests.
type Store struct {
	mu           sync.Mutex
	codes        map[string]core.Code
	services     map[string]core.Service
	slots        map[string]time.Time
	recipients   map[string]int
	deliveries   map[string]core.Delivery
	byProviderID map[string]string
	genSeq       int
	pingErr      error
}

// New creates a new in-memory Store. You may pass initial services to seed.
func New(initialServices ...core.Service) *Store {
	svcs := make(map[string]core.Service, len(initialServices))
	for _, s := range initialServices {
		svcs[s.Name] = s
	}
	return &Store{
		codes:        make(map[string]core.Code),
		services:     svcs,
		slots:        make(map[string]time.Time),
		recipients:   make(map[string]int),
		deliveries:   make(map[string]core.Delivery),
		byProviderID: make(map[string]string),
	}
}

// ScopedKey returns the composite key used for (service, owner) code storage.
func ScopedKey(service, owner string) string { return service + "\x00" + owner }

// SetPingError sets an error to be returned by Ping (for testing).
func (m *Store) SetPingError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pingErr = err
}

// CodeCount returns the number of stored codes (for testing).
func (m *Store) CodeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.codes)
}

// HasCode reports whether a code exists for (service, owner) (for testing).
func (m *Store) HasCode(service, owner string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.codes[ScopedKey(service, owner)]
	return ok
}

// GetService returns a copy of a stored service (for testing).
func (m *Store) GetService(name string) (core.Service, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.services[name]
	return s, ok
}

func (m *Store) Ping(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pingErr
}

func (m *Store) AuthenticateService(_ context.Context, keyHash string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, service := range m.services {
		if service.Active && service.KeyHash == keyHash {
			return name, true, nil
		}
	}
	return "", false, nil
}

func (m *Store) CreateService(_ context.Context, item core.Service) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.services[item.Name]; exists {
		return core.ErrDuplicateService
	}
	m.services[item.Name] = item
	return nil
}

func (m *Store) ListServices(context.Context) ([]core.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]core.Service, 0, len(m.services))
	for _, item := range m.services {
		item.KeyHash = ""
		items = append(items, item)
	}
	return items, nil
}

func (m *Store) RotateServiceKey(_ context.Context, name, keyHash string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.services[name]
	if !ok || !item.Active {
		return false, nil
	}
	item.KeyHash, item.UpdatedAt = keyHash, now
	m.services[name] = item
	return true, nil
}

func (m *Store) RevokeService(_ context.Context, name string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.services[name]
	if !ok {
		return false, nil
	}
	item.Active, item.UpdatedAt = false, now
	m.services[name] = item
	return true, nil
}

func (m *Store) Put(ctx context.Context, item core.Code) error {
	_, err := m.PutWithGeneration(ctx, item)
	return err
}

func (m *Store) PutWithGeneration(_ context.Context, item core.Code) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.genSeq++
	item.Generation = fmt.Sprintf("gen-%d", m.genSeq)
	item.Attempts, item.Consumed = 0, false
	m.codes[ScopedKey(item.Service, item.Owner)] = item
	return item.Generation, nil
}

func (m *Store) Validate(_ context.Context, service, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ScopedKey(service, owner)
	item, ok := m.codes[key]
	if !ok || item.Consumed || !item.ExpiresAt.After(now) || item.Attempts >= maxAttempts {
		return false, nil
	}
	if item.Code == code {
		delete(m.codes, key)
		return true, nil
	}
	item.Attempts++
	if item.Attempts >= maxAttempts {
		delete(m.codes, key)
	} else {
		m.codes[key] = item
	}
	return false, nil
}

func (m *Store) Delete(_ context.Context, service, owner string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ScopedKey(service, owner)
	_, ok := m.codes[key]
	delete(m.codes, key)
	return ok, nil
}

func (m *Store) DeleteGeneration(_ context.Context, service, owner, generation string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ScopedKey(service, owner)
	item, ok := m.codes[key]
	if !ok || item.Generation != generation {
		return false, nil
	}
	delete(m.codes, key)
	return true, nil
}

func (m *Store) AcquireSendSlot(_ context.Context, key string, now time.Time, cooldown time.Duration) (bool, time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key = "cooldown:" + key
	if avail, exists := m.slots[key]; exists && avail.After(now) {
		return false, avail.Sub(now), nil
	}
	m.slots[key] = now.Add(cooldown)
	return true, 0, nil
}

func (m *Store) ReleaseSendSlot(_ context.Context, key string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.slots, "cooldown:"+key)
	return nil
}

func (m *Store) AllowRecipient(_ context.Context, key string, now time.Time, window time.Duration, max int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if window <= 0 {
		window = time.Hour
	}
	bucketKey := fmt.Sprintf("rcpt:%s:%d", key, now.Truncate(window).Unix())
	m.recipients[bucketKey]++
	return m.recipients[bucketKey] <= max, nil
}

func (m *Store) AllowFixedWindow(_ context.Context, key string, now time.Time, window time.Duration, max int) (bool, time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if window <= 0 {
		window = time.Minute
	}
	bucketStart := now.Truncate(window)
	bucketKey := fmt.Sprintf("fixed:%s:%d", key, bucketStart.Unix())
	m.recipients[bucketKey]++
	if m.recipients[bucketKey] <= max {
		return true, 0, nil
	}
	retryAfter := bucketStart.Add(window).Sub(now)
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	return false, retryAfter, nil
}

// ReleaseFixedWindow releases a previously reserved fixed-window unit.
func (m *Store) ReleaseFixedWindow(_ context.Context, key string, now time.Time, window time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if window <= 0 {
		window = time.Minute
	}
	bucketKey := fmt.Sprintf("fixed:%s:%d", key, now.Truncate(window).Unix())
	if count := m.recipients[bucketKey]; count > 1 {
		m.recipients[bucketKey] = count - 1
	} else {
		delete(m.recipients, bucketKey)
	}
	return nil
}

func (m *Store) CreateDelivery(_ context.Context, d core.Delivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliveries[d.ID] = d
	return nil
}

func (m *Store) MarkDeliveryAccepted(_ context.Context, id, providerMsgID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return core.ErrDeliveryNotFound
	}
	d.ProviderMessageID = providerMsgID
	if d.Status == core.StatusPending {
		d.Status = core.StatusAccepted
	}
	d.UpdatedAt = now
	m.deliveries[id] = d
	if providerMsgID != "" {
		m.byProviderID[providerMsgID] = id
	}
	return nil
}

func (m *Store) MarkDeliveryFailed(_ context.Context, id string, errorCode *int, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return core.ErrDeliveryNotFound
	}
	d.Status = core.StatusFailed
	d.ErrorCode = errorCode
	d.UpdatedAt = now
	m.deliveries[id] = d
	return nil
}

func (m *Store) GetDelivery(_ context.Context, service, id string) (core.Delivery, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok || d.Service != service {
		return core.Delivery{}, false, nil
	}
	return d, true, nil
}

func (m *Store) UpdateDeliveryStatusByProviderID(_ context.Context, providerMsgID string, status core.DeliveryStatus, errorCode *int, now time.Time) (core.Delivery, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byProviderID[providerMsgID]
	if !ok {
		return core.Delivery{}, false, nil
	}
	d, ok := m.deliveries[id]
	if !ok {
		return core.Delivery{}, false, nil
	}
	if !core.CanTransitionStatus(d.Status, status) {
		return d, false, nil
	}
	d.Status = status
	if status == core.StatusFailed && errorCode != nil {
		c := *errorCode
		d.ErrorCode = &c
	}
	d.UpdatedAt = now
	m.deliveries[id] = d
	return d, true, nil
}

func (m *Store) MarkDeliveryReportedByProviderID(_ context.Context, providerMsgID string, now time.Time) (core.Delivery, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byProviderID[providerMsgID]
	if !ok {
		return core.Delivery{}, false, nil
	}
	d, ok := m.deliveries[id]
	if !ok {
		return core.Delivery{}, false, nil
	}
	if !core.CanTransitionStatus(d.Status, core.StatusReported) {
		return d, false, nil
	}
	d.Status = core.StatusReported
	d.UpdatedAt = now
	m.deliveries[id] = d
	return d, true, nil
}

func (m *Store) GetDeliveryByID(_ context.Context, id string) (core.Delivery, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return core.Delivery{}, false, nil
	}
	return d, true, nil
}

func (m *Store) ListDeliveries(_ context.Context, filter core.DeliveryFilter) (core.DeliveryPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var matched []core.Delivery
	for _, d := range m.deliveries {
		if filter.Service != "" && d.Service != filter.Service {
			continue
		}
		if filter.Channel != "" && string(d.Channel) != filter.Channel {
			continue
		}
		if filter.Status != "" && string(d.Status) != filter.Status {
			continue
		}
		if filter.Query != "" && !strings.Contains(d.ID, filter.Query) {
			continue
		}
		matched = append(matched, d)
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].ID > matched[j].ID
	})

	total := int64(len(matched))
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 20
	}
	totalPages := int((total + int64(pageSize) - 1) / int64(pageSize))
	if totalPages == 0 {
		totalPages = 1
	}
	start := (page - 1) * pageSize
	if start > len(matched) {
		start = len(matched)
	}
	end := start + pageSize
	if end > len(matched) {
		end = len(matched)
	}
	items := append([]core.Delivery(nil), matched[start:end]...)
	return core.DeliveryPage{
		Items:      items,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	}, nil
}

func (m *Store) SummarizeDeliveries(_ context.Context, recentFailLimit int) (core.DeliverySummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sum := core.DeliverySummary{
		ByStatus: make(map[core.DeliveryStatus]int64),
	}
	var fails []core.Delivery
	for _, d := range m.deliveries {
		sum.Total++
		sum.ByStatus[d.Status]++
		if d.Status == core.StatusFailed || d.Status == core.StatusReported {
			fails = append(fails, d)
		}
	}
	sort.Slice(fails, func(i, j int) bool {
		return fails[i].UpdatedAt.After(fails[j].UpdatedAt)
	})
	if recentFailLimit > 0 && len(fails) > recentFailLimit {
		fails = fails[:recentFailLimit]
	}
	sum.RecentFails = fails
	return sum, nil
}
