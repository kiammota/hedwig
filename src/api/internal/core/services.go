package core

import (
	"context"
	"time"
)

// Services implements service lifecycle and authentication use cases.
type Services struct {
	store ServiceStore
	now   func() time.Time
}

// NewServices constructs a Services use case.
func NewServices(store ServiceStore, now func() time.Time) *Services {
	if now == nil {
		now = time.Now
	}
	return &Services{store: store, now: now}
}

func (s *Services) Ping(ctx context.Context) error {
	return s.store.Ping(ctx)
}

func (s *Services) Authenticate(ctx context.Context, plainToken string) (string, bool, error) {
	return s.store.AuthenticateService(ctx, HashServiceKey(plainToken))
}

func (s *Services) Create(ctx context.Context, name, description string) (Service, string, error) {
	if !ServiceNamePattern.MatchString(name) {
		return Service{}, "", &ValidationError{Message: "service must be a lowercase slug (letters, numbers and hyphens)"}
	}
	if len(description) > 256 {
		return Service{}, "", &ValidationError{Message: "description must not exceed 256 characters"}
	}
	plain, hash, err := GenerateServiceKey()
	if err != nil {
		return Service{}, "", err
	}
	now := s.now().UTC()
	item := Service{
		Name:        name,
		Description: description,
		KeyHash:     hash,
		Active:      true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.store.CreateService(ctx, item); err != nil {
		return Service{}, "", err
	}
	return item, plain, nil
}

func (s *Services) List(ctx context.Context) ([]Service, error) {
	return s.store.ListServices(ctx)
}

func (s *Services) RotateKey(ctx context.Context, name string) (string, bool, error) {
	if !ServiceNamePattern.MatchString(name) {
		return "", false, &ValidationError{Message: "invalid service name"}
	}
	plain, hash, err := GenerateServiceKey()
	if err != nil {
		return "", false, err
	}
	updated, err := s.store.RotateServiceKey(ctx, name, hash, s.now().UTC())
	if err != nil {
		return "", false, err
	}
	return plain, updated, nil
}

func (s *Services) Revoke(ctx context.Context, name string) (bool, error) {
	if !ServiceNamePattern.MatchString(name) {
		return false, &ValidationError{Message: "invalid service name"}
	}
	return s.store.RevokeService(ctx, name, s.now().UTC())
}
