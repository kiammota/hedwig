package core

import (
	"context"
	"time"
)

// Codes implements code generation, storage, validation, and deletion use cases.
type Codes struct {
	store  CodeStore
	limits Limits
	now    func() time.Time
}

// NewCodes constructs a Codes use case.
func NewCodes(store CodeStore, limits Limits, now func() time.Time) *Codes {
	if now == nil {
		now = time.Now
	}
	return &Codes{store: store, limits: limits, now: now}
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
	code, err := GenerateCode(ctx, expression)
	if err != nil {
		return Code{}, err
	}
	expiresAt := c.now().UTC().Add(time.Duration(expiration) * time.Second)
	item := Code{
		Service:   service,
		Owner:     owner,
		Code:      code,
		ExpiresAt: expiresAt,
	}
	if err := c.store.Put(ctx, item); err != nil {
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
	valid, err := c.store.Validate(ctx, service, owner, code, c.now().UTC(), c.limits.MaxAttempts)
	if err != nil {
		return "", false, err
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
