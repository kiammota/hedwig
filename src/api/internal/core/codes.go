package core

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// Codes implements code generation, storage, validation, and deletion use cases.
type Codes struct {
	store   CodeStore
	limiter RateLimiter
	limits  Limits
	now     func() time.Time
}

// NewCodes constructs a Codes use case.
func NewCodes(store CodeStore, limits Limits, now func() time.Time) *Codes {
	if now == nil {
		now = time.Now
	}
	limiter, _ := store.(RateLimiter)
	return &Codes{store: store, limiter: limiter, limits: limits, now: now}
}

// Raw generates a code from an RFC 9485 I-Regexp without persisting it.
func (c *Codes) Raw(ctx context.Context, expression string) (string, error) {
	return GenerateCode(ctx, expression)
}

// Create generates and stores a new code for (service, owner), replacing any existing one.
func (c *Codes) Create(ctx context.Context, service, rawOwner, expression string, expSeconds *int) (Code, error) {
	owner, err := ValidateOwner(rawOwner, c.limits.MaxOwnerLength)
	if err != nil {
		return Code{}, err
	}
	expiration, err := ValidateExpiration(expSeconds, c.limits.DefaultExpirationSeconds, c.limits.MaxExpirationSeconds)
	if err != nil {
		return Code{}, err
	}
	now := c.now().UTC()
	reserved := false
	if c.limiter != nil {
		max := c.limits.MaxCodeCreationsPerOwnerPerHour
		if max < 1 {
			max = 10
		}
		allowed, retryAfter, limitErr := c.limiter.AllowFixedWindow(ctx, fmt.Sprintf("code-create:%s:%s", service, owner), now, time.Hour, max)
		if limitErr != nil {
			return Code{}, fmt.Errorf("%w: %v", ErrStorageUnavailable, limitErr)
		}
		if !allowed {
			return Code{}, &RateLimitedError{RetryAfter: retryAfter, Message: "code creation limit exceeded"}
		}
		reserved = true
	}
	releaseReservation := func() {
		if reserved && c.limiter != nil {
			_ = c.limiter.ReleaseFixedWindow(ctx, fmt.Sprintf("code-create:%s:%s", service, owner), now, time.Hour)
		}
	}
	code, err := GenerateCode(ctx, expression)
	if err != nil {
		releaseReservation()
		return Code{}, err
	}
	expiresAt := now.Add(time.Duration(expiration) * time.Second)
	item := Code{
		Service:   service,
		Owner:     owner,
		Code:      code,
		ExpiresAt: expiresAt,
	}
	if err := c.store.Put(ctx, item); err != nil {
		releaseReservation()
		return Code{}, err
	}
	return item, nil
}

// Validate checks and consumes a stored code for (service, owner).
func (c *Codes) Validate(ctx context.Context, service, rawOwner, code string) (string, bool, error) {
	owner, err := ValidateOwner(rawOwner, c.limits.MaxOwnerLength)
	if err != nil {
		return "", false, &ValidationError{Message: "owner is required"}
	}
	if !ValidCode(code) {
		return "", false, &ValidationError{Message: "owner and an ASCII alphanumeric code between 1 and 256 characters are required"}
	}
	now := c.now().UTC()
	reserved := false
	if c.limiter != nil {
		max := c.limits.MaxValidationFailuresPerOwnerPerHour
		if max < 1 {
			max = 10
		}
		allowed, retryAfter, limitErr := c.limiter.AllowFixedWindow(ctx, fmt.Sprintf("verify:%s:%s", service, owner), now, time.Hour, max)
		if limitErr != nil {
			return "", false, fmt.Errorf("%w: %v", ErrStorageUnavailable, limitErr)
		}
		if !allowed {
			return "", false, &RateLimitedError{RetryAfter: retryAfter, Message: "validation attempt limit exceeded"}
		}
		reserved = true
	}
	valid, err := c.store.Validate(ctx, service, owner, code, now, c.limits.MaxAttempts)
	if err != nil || valid {
		if reserved && c.limiter != nil {
			if releaseErr := c.limiter.ReleaseFixedWindow(ctx, fmt.Sprintf("verify:%s:%s", service, owner), now, time.Hour); releaseErr != nil {
				slog.Error("successful validation rate-limit reservation cleanup failed", "service", service, "owner", owner, "error", releaseErr)
			}
		}
		if err != nil {
			return "", false, err
		}
	}
	return owner, valid, nil
}

// Delete removes any active code for (service, owner).
func (c *Codes) Delete(ctx context.Context, service, rawOwner string) (bool, error) {
	owner, err := ValidateOwner(rawOwner, c.limits.MaxOwnerLength)
	if err != nil {
		return false, err
	}
	return c.store.Delete(ctx, service, owner)
}
