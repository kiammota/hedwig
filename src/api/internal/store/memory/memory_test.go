package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/store/memory"
)

func TestMemoryStoreCodeLifecycleAndGenerationSafety(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	gen1, err := st.PutWithGeneration(ctx, core.Code{
		Service:   "alpha",
		Owner:     "u1",
		Code:      "111111",
		ExpiresAt: now.Add(5 * time.Minute),
	})
	if err != nil || gen1 == "" {
		t.Fatalf("PutWithGeneration = %q, %v", gen1, err)
	}

	// Wrong attempt increments attempts; maxAttempts=2 deletes on 2nd wrong try.
	valid, err := st.Validate(ctx, "alpha", "u1", "000000", now, 2)
	if err != nil || valid {
		t.Fatalf("wrong attempt 1 = %v, %v", valid, err)
	}
	valid, err = st.Validate(ctx, "alpha", "u1", "000000", now, 2)
	if err != nil || valid {
		t.Fatalf("wrong attempt 2 = %v, %v", valid, err)
	}
	if st.HasCode("alpha", "u1") {
		t.Fatal("expected code to be deleted after reaching maxAttempts")
	}

	// Replace with gen2 then gen3; DeleteGeneration with gen2 must NOT delete gen3.
	gen2, err := st.PutWithGeneration(ctx, core.Code{
		Service:   "alpha",
		Owner:     "u1",
		Code:      "222222",
		ExpiresAt: now.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	gen3, err := st.PutWithGeneration(ctx, core.Code{
		Service:   "alpha",
		Owner:     "u1",
		Code:      "333333",
		ExpiresAt: now.Add(5 * time.Minute),
	})
	if err != nil || gen3 == gen2 {
		t.Fatalf("gen3 = %q, gen2 = %q, err = %v", gen3, gen2, err)
	}

	deleted, err := st.DeleteGeneration(ctx, "alpha", "u1", gen2)
	if err != nil || deleted {
		t.Fatalf("DeleteGeneration stale = %v, %v, want false", deleted, err)
	}
	if !st.HasCode("alpha", "u1") {
		t.Fatal("gen3 must still exist")
	}

	// Validating gen3 succeeds once and consumes it.
	valid, err = st.Validate(ctx, "alpha", "u1", "333333", now, 5)
	if err != nil || !valid {
		t.Fatalf("valid validate = %v, %v", valid, err)
	}
	valid, err = st.Validate(ctx, "alpha", "u1", "333333", now, 5)
	if err != nil || valid {
		t.Fatalf("second validate must return false, got %v, %v", valid, err)
	}
}

func TestMemoryStoreServicesAndRateLimiter(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	svc := core.Service{Name: "alpha", KeyHash: "hash1", Active: true, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateService(ctx, svc); !errors.Is(err, core.ErrDuplicateService) {
		t.Fatalf("duplicate service err = %v, want ErrDuplicateService", err)
	}
	name, ok, err := st.AuthenticateService(ctx, "hash1")
	if err != nil || !ok || name != "alpha" {
		t.Fatalf("auth = %q %v %v", name, ok, err)
	}
	if revoked, err := st.RevokeService(ctx, "alpha", now); err != nil || !revoked {
		t.Fatalf("RevokeService = %v %v", revoked, err)
	}
	if rotated, err := st.RotateServiceKey(ctx, "alpha", "new-hash", now); err != nil || rotated {
		t.Fatalf("RotateServiceKey must not reactivate revoked service: %v %v", rotated, err)
	}
	if _, active, err := st.AuthenticateService(ctx, "new-hash"); err != nil || active {
		t.Fatalf("revoked service authenticated new key: %v %v", active, err)
	}

	// Rate limiter cooldown & release.
	ok, wait, err := st.AcquireSendSlot(ctx, "k1", now, time.Minute)
	if err != nil || !ok || wait != 0 {
		t.Fatalf("first AcquireSendSlot = %v %v %v", ok, wait, err)
	}
	ok, wait, err = st.AcquireSendSlot(ctx, "k1", now.Add(15*time.Second), time.Minute)
	if err != nil || ok || wait != 45*time.Second {
		t.Fatalf("second AcquireSendSlot = %v %v %v", ok, wait, err)
	}
	if err := st.ReleaseSendSlot(ctx, "k1", now); err != nil {
		t.Fatal(err)
	}
	ok, _, err = st.AcquireSendSlot(ctx, "k1", now.Add(15*time.Second), time.Minute)
	if err != nil || !ok {
		t.Fatalf("AcquireSendSlot after release = %v %v", ok, err)
	}

	// Hourly recipient cap.
	for i := 0; i < 2; i++ {
		allowed, err := st.AllowRecipient(ctx, "r1", now, time.Hour, 2)
		if err != nil || !allowed {
			t.Fatalf("AllowRecipient %d = %v %v", i, allowed, err)
		}
	}
	allowed, err := st.AllowRecipient(ctx, "r1", now, time.Hour, 2)
	if err != nil || allowed {
		t.Fatalf("AllowRecipient 3 = %v %v, want false", allowed, err)
	}
	allowed, err = st.AllowRecipient(ctx, "r1", now.Add(time.Hour), time.Hour, 2)
	if err != nil || !allowed {
		t.Fatalf("AllowRecipient new hour bucket = %v %v, want true", allowed, err)
	}
}

func TestMemoryStoreDeliveries(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	d := core.Delivery{
		ID:         "dl_0123456789abcdef0123456789abcdef",
		Service:    "alpha",
		Owner:      "u1",
		Channel:    core.ChannelWhatsApp,
		Template:   "login",
		Locale:     "en-US",
		Status:     core.StatusPending,
		Generation: "gen-1",
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now.Add(5 * time.Minute),
	}
	if err := st.CreateDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDeliveryAccepted(ctx, d.ID, "wamid.1", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	// Cross-service isolation.
	if _, found, err := st.GetDelivery(ctx, "beta", d.ID); err != nil || found {
		t.Fatalf("cross-service GetDelivery = %v, %v", found, err)
	}

	// Forward status update.
	updated, ok, err := st.UpdateDeliveryStatusByProviderID(ctx, "wamid.1", core.StatusDelivered, nil, now.Add(2*time.Second))
	if err != nil || !ok || updated.Status != core.StatusDelivered {
		t.Fatalf("UpdateDeliveryStatusByProviderID = %+v %v %v", updated, ok, err)
	}
	// Regressing delivered -> sent is ignored.
	_, ok, err = st.UpdateDeliveryStatusByProviderID(ctx, "wamid.1", core.StatusSent, nil, now.Add(3*time.Second))
	if err != nil || ok {
		t.Fatalf("regressing transition should be ignored, got ok=%v err=%v", ok, err)
	}
}

func TestMemoryStoreListAndSummarizeDeliveries(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	items := []core.Delivery{
		{
			ID:        "dl_00000000000000000000000000000001",
			Service:   "alpha",
			Owner:     "u1",
			Channel:   core.ChannelEmail,
			Template:  "login",
			Locale:    "en",
			Status:    core.StatusDelivered,
			CreatedAt: now.Add(-2 * time.Minute),
			UpdatedAt: now.Add(-2 * time.Minute),
			ExpiresAt: now.Add(5 * time.Minute),
		},
		{
			ID:        "dl_00000000000000000000000000000002",
			Service:   "beta",
			Owner:     "u2",
			Channel:   core.ChannelWhatsApp,
			Template:  "login",
			Locale:    "pt-BR",
			Status:    core.StatusFailed,
			CreatedAt: now.Add(-1 * time.Minute),
			UpdatedAt: now.Add(-1 * time.Minute),
			ExpiresAt: now.Add(5 * time.Minute),
		},
		{
			ID:        "dl_00000000000000000000000000000003",
			Service:   "alpha",
			Owner:     "u3",
			Channel:   core.ChannelWhatsApp,
			Template:  "login",
			Locale:    "pt-BR",
			Status:    core.StatusReported,
			CreatedAt: now,
			UpdatedAt: now,
			ExpiresAt: now.Add(5 * time.Minute),
		},
	}
	for _, d := range items {
		if err := st.CreateDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
	}

	page, err := st.ListDeliveries(ctx, core.DeliveryFilter{Service: "alpha", Page: 1, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || page.TotalPages != 2 || len(page.Items) != 1 || page.Items[0].ID != "dl_00000000000000000000000000000003" {
		t.Fatalf("unexpected page: %+v", page)
	}

	sum, err := st.SummarizeDeliveries(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 3 || sum.ByStatus[core.StatusFailed] != 1 || sum.ByStatus[core.StatusReported] != 1 || len(sum.RecentFails) != 2 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
}

func TestMemoryStoreAllowFixedWindow(t *testing.T) {
	st := memory.New()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 10, 0, 15, 0, time.UTC)

	for i := 0; i < 2; i++ {
		allowed, retryAfter, err := st.AllowFixedWindow(ctx, "evo:global", now, time.Minute, 2)
		if err != nil || !allowed || retryAfter != 0 {
			t.Fatalf("call %d = (%v, %v, %v), want (true, 0, nil)", i+1, allowed, retryAfter, err)
		}
	}

	allowed, retryAfter, err := st.AllowFixedWindow(ctx, "evo:global", now, time.Minute, 2)
	if err != nil || allowed {
		t.Fatalf("3rd call = (%v, %v, %v), want allowed=false", allowed, retryAfter, err)
	}
	if retryAfter != 45*time.Second {
		t.Fatalf("retryAfter = %v, want 45s", retryAfter)
	}

	// Next minute window succeeds again.
	allowed, _, err = st.AllowFixedWindow(ctx, "evo:global", now.Add(time.Minute), time.Minute, 2)
	if err != nil || !allowed {
		t.Fatalf("next window = (%v, %v), want true", allowed, err)
	}

	allowed, _, err = st.AllowFixedWindow(ctx, "verify:owner", now, time.Hour, 1)
	if err != nil || !allowed {
		t.Fatalf("fixed-window reservation = %v %v", allowed, err)
	}
	if err := st.ReleaseFixedWindow(ctx, "verify:owner", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	allowed, _, err = st.AllowFixedWindow(ctx, "verify:owner", now, time.Hour, 1)
	if err != nil || !allowed {
		t.Fatalf("fixed-window after release = %v %v", allowed, err)
	}
}
