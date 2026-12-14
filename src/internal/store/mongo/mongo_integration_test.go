package mongo

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"codegen/internal/core"
)

// This test exercises the real MongoDB driver and indexes. CI supplies a MongoDB service;
// local runs can opt in with HEDWIG_TEST_MONGODB_URI (or CODEGEN_TEST_MONGODB_URI).
func TestMongoStoreIntegration(t *testing.T) {
	uri := os.Getenv("HEDWIG_TEST_MONGODB_URI")
	if uri == "" {
		uri = os.Getenv("CODEGEN_TEST_MONGODB_URI")
	}
	if uri == "" {
		t.Skip("HEDWIG_TEST_MONGODB_URI is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(8 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	dbName := "codegen_test_" + bson.NewObjectID().Hex()
	db := client.Database(dbName)
	defer func() { _ = db.Drop(context.Background()) }()

	// Seed an old-format document to verify automatic migration into service=legacy.
	_, err = db.Collection("codes").InsertOne(ctx, bson.D{
		{Key: "_id", Value: "old-owner"}, {Key: "code", Value: "123456"},
		{Key: "expires_at", Value: time.Now().UTC().Add(time.Minute)}, {Key: "attempts", Value: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	valid, err := store.Validate(ctx, "legacy", "old-owner", "123456", time.Now().UTC(), 5)
	if err != nil || !valid {
		t.Fatalf("legacy migrated validation = %v, %v", valid, err)
	}

	// The compound index must permit one owner in different services but reject
	// a second document for the same service/owner pair.
	indexExpiry := time.Now().UTC().Add(time.Minute)
	if err := store.Put(ctx, core.Code{Service: "integration", Owner: "unique-owner", Code: "111111", ExpiresAt: indexExpiry}); err != nil {
		t.Fatal(err)
	}
	_, duplicateErr := store.codes.InsertOne(ctx, bson.D{
		{Key: "service", Value: "integration"}, {Key: "owner", Value: "unique-owner"},
		{Key: "code", Value: "222222"}, {Key: "expires_at", Value: indexExpiry},
	})
	if !mongo.IsDuplicateKeyError(duplicateErr) {
		t.Fatalf("compound service/owner index did not reject duplicate: %v", duplicateErr)
	}

	keyHash := core.HashServiceKey("integration-key")
	now := time.Now().UTC()
	if err := store.CreateService(ctx, core.Service{Name: "integration", KeyHash: keyHash, Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	name, ok, err := store.AuthenticateService(ctx, keyHash)
	if err != nil || !ok || name != "integration" {
		t.Fatalf("authenticate = %q %v %v", name, ok, err)
	}

	for _, service := range []string{"integration", "other"} {
		if err := store.Put(ctx, core.Code{Service: service, Owner: "same-owner", Code: "654321", ExpiresAt: now.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	valid, err = store.Validate(ctx, "integration", "same-owner", "654321", now, 5)
	if err != nil || !valid {
		t.Fatalf("scoped validate = %v, %v", valid, err)
	}
	valid, err = store.Validate(ctx, "other", "same-owner", "654321", now, 5)
	if err != nil || !valid {
		t.Fatalf("other service must retain independent code: %v, %v", valid, err)
	}

	// Wrong attempts are persisted atomically and invalidate the code at the limit.
	if err := store.Put(ctx, core.Code{Service: "integration", Owner: "attempt-owner", Code: "333333", ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		got, validateErr := store.Validate(ctx, "integration", "attempt-owner", "999999", time.Now().UTC(), 2)
		if validateErr != nil || got {
			t.Fatalf("wrong attempt %d = %v, %v", attempt+1, got, validateErr)
		}
	}
	got, err := store.Validate(ctx, "integration", "attempt-owner", "333333", time.Now().UTC(), 2)
	if err != nil || got {
		t.Fatalf("code should be removed at max attempts: %v, %v", got, err)
	}

	// Concurrent validations of one code must have exactly one successful consumer.
	if err := store.Put(ctx, core.Code{Service: "integration", Owner: "concurrent-owner", Code: "777777", ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	const validators = 24
	var wg sync.WaitGroup
	results := make(chan bool, validators)
	errorsCh := make(chan error, validators)
	for i := 0; i < validators; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, validateErr := store.Validate(ctx, "integration", "concurrent-owner", "777777", time.Now().UTC(), 5)
			if validateErr != nil {
				errorsCh <- validateErr
				return
			}
			results <- got
		}()
	}
	wg.Wait()
	close(results)
	close(errorsCh)
	for validateErr := range errorsCh {
		t.Fatalf("concurrent validate: %v", validateErr)
	}
	successes := 0
	for got := range results {
		if got {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent validations succeeded %d times, want exactly 1", successes)
	}

	if found, err := store.Delete(ctx, "integration", "missing"); err != nil || found {
		t.Fatalf("delete missing = %v, %v", found, err)
	}

	// DeleteGeneration deletes only a matching generation.
	gen1, err := store.PutWithGeneration(ctx, core.Code{Service: "integration", Owner: "gen-owner", Code: "121212", ExpiresAt: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	gen2, err := store.PutWithGeneration(ctx, core.Code{Service: "integration", Owner: "gen-owner", Code: "343434", ExpiresAt: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := store.DeleteGeneration(ctx, "integration", "gen-owner", gen1)
	if err != nil || deleted {
		t.Fatalf("stale DeleteGeneration = %v, %v", deleted, err)
	}
	deleted, err = store.DeleteGeneration(ctx, "integration", "gen-owner", gen2)
	if err != nil || !deleted {
		t.Fatalf("matching DeleteGeneration = %v, %v", deleted, err)
	}

	// AcquireSendSlot under concurrency: exactly one goroutine succeeds.
	const senders = 16
	var slotWG sync.WaitGroup
	slotResults := make(chan bool, senders)
	slotErrors := make(chan error, senders)
	slotNow := time.Now().UTC()
	for i := 0; i < senders; i++ {
		slotWG.Add(1)
		go func() {
			defer slotWG.Done()
			acquired, _, slotErr := store.AcquireSendSlot(ctx, "cd:integration:race-owner:email", slotNow, 30*time.Second)
			if slotErr != nil {
				slotErrors <- slotErr
				return
			}
			slotResults <- acquired
		}()
	}
	slotWG.Wait()
	close(slotResults)
	close(slotErrors)
	for slotErr := range slotErrors {
		t.Fatalf("concurrent AcquireSendSlot: %v", slotErr)
	}
	slotWins := 0
	for acquired := range slotResults {
		if acquired {
			slotWins++
		}
	}
	if slotWins != 1 {
		t.Fatalf("concurrent AcquireSendSlot succeeded %d times, want 1", slotWins)
	}

	acquired, retryAfter, err := store.AcquireSendSlot(ctx, "cd:integration:race-owner:email", slotNow.Add(10*time.Second), 30*time.Second)
	if err != nil || acquired || retryAfter <= 0 {
		t.Fatalf("cooldown before available_at = %v, %v, %v", acquired, retryAfter, err)
	}
	acquired, _, err = store.AcquireSendSlot(ctx, "cd:integration:race-owner:email", slotNow.Add(31*time.Second), 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("cooldown after available_at = %v, %v", acquired, err)
	}

	if err := store.ReleaseSendSlot(ctx, "cd:integration:race-owner:email", slotNow.Add(31*time.Second)); err != nil {
		t.Fatal(err)
	}
	acquired, _, err = store.AcquireSendSlot(ctx, "cd:integration:race-owner:email", slotNow.Add(31*time.Second), 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("after ReleaseSendSlot = %v, %v", acquired, err)
	}

	for i := 0; i < 2; i++ {
		allowed, rcErr := store.AllowRecipient(ctx, "rc:integration:hash1:100", slotNow, time.Hour, 2)
		if rcErr != nil || !allowed {
			t.Fatalf("AllowRecipient %d = %v, %v", i+1, allowed, rcErr)
		}
	}
	allowed, err := store.AllowRecipient(ctx, "rc:integration:hash1:100", slotNow, time.Hour, 2)
	if err != nil || allowed {
		t.Fatalf("AllowRecipient 3rd = %v, %v, want false", allowed, err)
	}
	allowed, err = store.AllowRecipient(ctx, "rc:integration:hash1:101", slotNow.Add(time.Hour), time.Hour, 2)
	if err != nil || !allowed {
		t.Fatalf("AllowRecipient next bucket = %v, %v, want true", allowed, err)
	}

	// Delivery lifecycle & atomic forward-only status updates.
	dlID := "dl_0123456789abcdef0123456789abcdef"
	err = store.CreateDelivery(ctx, core.Delivery{
		ID:              dlID,
		Service:         "integration",
		Owner:           "wa-user",
		Channel:         core.ChannelWhatsApp,
		Template:        "login",
		Locale:          "pt-BR",
		Generation:      gen2,
		Status:          core.StatusPending,
		RecipientHash:   "h1",
		RecipientMasked: "+55*********99",
		CreatedAt:       now,
		UpdatedAt:       now,
		ExpiresAt:       now.Add(core.DeliveryRecordTTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeliveryAccepted(ctx, dlID, "wamid.test1", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.GetDelivery(ctx, "other", dlID); err != nil || found {
		t.Fatalf("cross-service GetDelivery = %v, %v", found, err)
	}
	gotDeliv, found, err := store.GetDelivery(ctx, "integration", dlID)
	if err != nil || !found || gotDeliv.Status != core.StatusAccepted {
		t.Fatalf("GetDelivery = %+v, %v, %v", gotDeliv, found, err)
	}

	// Out-of-order: delivered -> sent must be rejected atomically.
	if _, updated, err := store.UpdateDeliveryStatusByProviderID(ctx, "wamid.test1", core.StatusDelivered, nil, now.Add(2*time.Second)); err != nil || !updated {
		t.Fatalf("update delivered = %v, %v", updated, err)
	}
	if _, updated, err := store.UpdateDeliveryStatusByProviderID(ctx, "wamid.test1", core.StatusSent, nil, now.Add(3*time.Second)); err != nil || updated {
		t.Fatalf("backward update sent after delivered = %v, %v", updated, err)
	}
	errCode := 131026
	if _, updated, err := store.UpdateDeliveryStatusByProviderID(ctx, "wamid.test1", core.StatusFailed, &errCode, now.Add(4*time.Second)); err != nil || updated {
		t.Fatalf("failed after delivered must not apply = %v, %v", updated, err)
	}
}
