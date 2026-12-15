package evolution

import (
	"context"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// HealthSnapshot describes the cached Evolution instance connection state.
type HealthSnapshot struct {
	State      string    `json:"state"`
	Known      bool      `json:"known"`
	Open       bool      `json:"open"`
	LastCheck  time.Time `json:"last_check,omitempty"`
	LastChange time.Time `json:"last_change,omitempty"`
}

// HealthCache caches the Evolution instance connection state in memory.
type HealthCache struct {
	mu         sync.RWMutex
	state      string
	lastCheck  time.Time
	lastChange time.Time
	now        func() time.Time
}

// NewHealthCache creates a new HealthCache.
func NewHealthCache(now func() time.Time) *HealthCache {
	if now == nil {
		now = time.Now
	}
	return &HealthCache{now: now}
}

// Update records a newly observed connection state.
func (h *HealthCache) Update(state string) {
	if h == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSpace(state))
	if norm == "" {
		return
	}
	now := h.now().UTC()
	h.mu.Lock()
	if h.state != norm {
		h.state = norm
		h.lastChange = now
	}
	h.lastCheck = now
	h.mu.Unlock()
}

// Snapshot returns a thread-safe copy of the cached state.
func (h *HealthCache) Snapshot() HealthSnapshot {
	if h == nil {
		return HealthSnapshot{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return HealthSnapshot{
		State:      h.state,
		Known:      h.state != "",
		Open:       h.state == "open",
		LastCheck:  h.lastCheck,
		LastChange: h.lastChange,
	}
}

// ConnectionDown reports whether the state is known and not "open".
func (h *HealthCache) ConnectionDown() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.state != "" && h.state != "open"
}

// StartPoller polls FetchConnectionState every baseInterval (with +/- jitter) until ctx is cancelled.
func StartPoller(
	ctx context.Context,
	sender *Sender,
	cache *HealthCache,
	baseInterval time.Duration,
	jitter time.Duration,
	onSample func(open bool),
) {
	if sender == nil || cache == nil {
		return
	}
	if baseInterval <= 0 {
		baseInterval = 30 * time.Second
	}
	if jitter < 0 {
		jitter = 0
	}

	pollOnce := func() {
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		state, err := sender.FetchConnectionState(reqCtx)
		if err != nil {
			cache.Update("close")
			if onSample != nil {
				onSample(false)
			}
			return
		}
		cache.Update(state)
		if onSample != nil {
			onSample(state == "open")
		}
	}

	go func() {
		pollOnce()
		for {
			delay := baseInterval
			if jitter > 0 {
				offset := time.Duration(rand.Int63n(int64(2*jitter)+1)) - jitter
				delay += offset
				if delay < time.Second {
					delay = time.Second
				}
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				pollOnce()
			}
		}
	}()
}
