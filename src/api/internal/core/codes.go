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

// Raw generates a numeric code without persisting it.
func (c *Codes) Raw(digits int) (string, error) {
	if err := ValidateDigits(digits, c.limits.MinDigits, c.limits.MaxDigits); err != nil {
		return "", err
	}
	return GenerateCode(digits, c.limits.MinDigits, c.limits.MaxDigits)
}

// Create generates and stores a new code for (service, owner), replacing any existing one.
func (c *Codes) Create(ctx context.Context, service, rawOwner string, digits int, expSeconds *int) (Code, error) {
	owner, err := ValidateOwner(rawOwner, c.limits.MaxOwnerLength)
	if err != nil {
		return Code{}, err
	}
	if err := ValidateDigits(digits, c.limits.MinDigits, c.limits.MaxDigits); err != nil {
		return Code{}, err
	}
	expiration, err := ValidateExpiration(expSeconds, c.limits.DefaultExpirationSeconds, c.limits.MaxExpirationSeconds)
	if err != nil {
		return Code{}, err
	}
	code, err := GenerateCode(digits, c.limits.MinDigits, c.limits.MaxDigits)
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
		return "", false, &ValidationError{Message: "owner and a numeric code within configured limits are required"}
	}
	if !ValidNumericCode(code, c.limits.MinDigits, c.limits.MaxDigits) {
		return "", false, &ValidationError{Message: "owner and a numeric code within configured limits are required"}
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
