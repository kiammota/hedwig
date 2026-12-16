package mongo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"hedwig/internal/core"
)

// Store implements core.Store backed by MongoDB.
type Store struct {
	codes      *mongo.Collection
	services   *mongo.Collection
	limits     *mongo.Collection
	deliveries *mongo.Collection
}

// New initializes MongoDB collections, runs the legacy migration, and ensures indexes.
func New(ctx context.Context, db *mongo.Database) (*Store, error) {
	if len([]byte(strings.TrimSpace(os.Getenv("HEDWIG_HASH_KEY")))) < 32 {
		return nil, errors.New("HEDWIG_HASH_KEY must be set to at least 32 bytes")
	}
	if err := db.Client().Ping(ctx, nil); err != nil {
		return nil, err
	}
	codes := db.Collection("codes")
	services := db.Collection("services")
	limits := db.Collection("limits")
	deliveries := db.Collection("deliveries")

	// Preserve pre-multiservice records and assign them to the reserved legacy service.
	_, err := codes.UpdateMany(ctx, bson.D{{Key: "service", Value: bson.D{{Key: "$exists", Value: false}}}}, mongo.Pipeline{
		{{Key: "$set", Value: bson.D{
			{Key: "service", Value: "legacy"},
			{Key: "owner", Value: bson.D{{Key: "$toString", Value: "$_id"}}},
			{Key: "generation", Value: bson.D{{Key: "$concat", Value: bson.A{"legacy:", bson.D{{Key: "$toString", Value: "$_id"}}}}}},
			{Key: "attempts", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}}},
			{Key: "consumed", Value: false},
		}}},
	})
	if err != nil {
		return nil, err
	}
	if err := migratePlaintextCodes(ctx, codes); err != nil {
		return nil, err
	}

	_, err = codes.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "service", Value: 1}, {Key: "owner", Value: 1}}, Options: options.Index().SetUnique(true).SetName("service_owner_unique")},
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
	})
	if err != nil {
		return nil, err
	}

	_, err = services.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "key_hash", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("service_key_hash_unique"),
	})
	if err != nil {
		return nil, err
	}

	_, err = limits.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "expires_at", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(0),
	})
	if err != nil {
		return nil, err
	}

	_, err = deliveries.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
		{Keys: bson.D{{Key: "provider_message_id", Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true).SetName("delivery_provider_msg_id_unique")},
		{Keys: bson.D{{Key: "service", Value: 1}, {Key: "_id", Value: 1}}, Options: options.Index().SetName("delivery_service_id")},
		{Keys: bson.D{{Key: "service", Value: 1}, {Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}, Options: options.Index().SetName("delivery_service_created_id")},
		{Keys: bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}, Options: options.Index().SetName("delivery_created_id")},
		{Keys: bson.D{{Key: "status", Value: 1}, {Key: "updated_at", Value: -1}}, Options: options.Index().SetName("delivery_status_updated")},
	})
	if err != nil {
		return nil, err
	}

	return &Store{
		codes:      codes,
		services:   services,
		limits:     limits,
		deliveries: deliveries,
	}, nil
}

// migratePlaintextCodes re-hashes codes written by older versions before the
// service starts accepting traffic. Existing codes remain usable, but the
// plaintext field is removed from every migrated document.
func migratePlaintextCodes(ctx context.Context, codes *mongo.Collection) error {
	cur, err := codes.Find(ctx, bson.D{
		{Key: "code_hash", Value: bson.D{{Key: "$exists", Value: false}}},
		{Key: "code", Value: bson.D{{Key: "$type", Value: "string"}}},
	})
	if err != nil {
		return err
	}
	defer cur.Close(ctx)

	for cur.Next(ctx) {
		var legacy struct {
			ID      any    `bson:"_id"`
			Service string `bson:"service"`
			Owner   string `bson:"owner"`
			Code    string `bson:"code"`
		}
		if err := cur.Decode(&legacy); err != nil {
			return err
		}
		hash := core.HashVerificationCode(legacy.Service, legacy.Owner, legacy.Code)
		_, err := codes.UpdateOne(ctx,
			bson.D{
				{Key: "_id", Value: legacy.ID},
				{Key: "code_hash", Value: bson.D{{Key: "$exists", Value: false}}},
				{Key: "code", Value: legacy.Code},
			},
			bson.D{
				{Key: "$set", Value: bson.D{{Key: "code_hash", Value: hash}}},
				{Key: "$unset", Value: bson.D{{Key: "code", Value: ""}}},
			},
		)
		if err != nil {
			return err
		}
	}
	return cur.Err()
}

func (s *Store) Ping(ctx context.Context) error {
	return s.codes.Database().Client().Ping(ctx, nil)
}

func (s *Store) AuthenticateService(ctx context.Context, keyHash string) (string, bool, error) {
	var item struct {
		Name string `bson:"_id"`
	}
	err := s.services.FindOne(ctx, bson.D{{Key: "key_hash", Value: keyHash}, {Key: "active", Value: true}}, options.FindOne().SetProjection(bson.D{{Key: "_id", Value: 1}})).Decode(&item)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return item.Name, true, nil
}

func (s *Store) CreateService(ctx context.Context, item core.Service) error {
	_, err := s.services.InsertOne(ctx, item)
	if mongo.IsDuplicateKeyError(err) {
		return core.ErrDuplicateService
	}
	return err
}

func (s *Store) ListServices(ctx context.Context) ([]core.Service, error) {
	cur, err := s.services.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	items := make([]core.Service, 0)
	if err := cur.All(ctx, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Store) RotateServiceKey(ctx context.Context, name, keyHash string, now time.Time) (bool, error) {
	res, err := s.services.UpdateOne(ctx, bson.D{{Key: "_id", Value: name}, {Key: "active", Value: true}}, bson.D{{Key: "$set", Value: bson.D{{Key: "key_hash", Value: keyHash}, {Key: "updated_at", Value: now}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}

func (s *Store) RevokeService(ctx context.Context, name string, now time.Time) (bool, error) {
	res, err := s.services.UpdateOne(ctx, bson.D{{Key: "_id", Value: name}}, bson.D{{Key: "$set", Value: bson.D{{Key: "active", Value: false}, {Key: "updated_at", Value: now}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}

func (s *Store) Put(ctx context.Context, item core.Code) error {
	_, err := s.PutWithGeneration(ctx, item)
	return err
}

func (s *Store) PutWithGeneration(ctx context.Context, item core.Code) (string, error) {
	item.Generation = bson.NewObjectID().Hex()
	item.Code = core.HashVerificationCode(item.Service, item.Owner, item.Code)
	item.Attempts = 0
	item.Consumed = false
	filter := bson.D{{Key: "service", Value: item.Service}, {Key: "owner", Value: item.Owner}}
	_, err := s.codes.ReplaceOne(ctx, filter, item, options.Replace().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		// Another request may have inserted the unique service/owner record
		// after this request observed it as missing. Retry as an update first.
		var retryErr error
		var result *mongo.UpdateResult
		result, retryErr = s.codes.ReplaceOne(ctx, filter, item)
		if retryErr == nil && result.MatchedCount == 0 {
			_, retryErr = s.codes.ReplaceOne(ctx, filter, item, options.Replace().SetUpsert(true))
		}
		err = retryErr
	}
	if err != nil {
		return "", err
	}
	return item.Generation, nil
}

func (s *Store) Validate(ctx context.Context, service, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	codeHash := core.HashVerificationCode(service, owner, code)
	filter := bson.D{
		{Key: "service", Value: service},
		{Key: "owner", Value: owner},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}},
		{Key: "consumed", Value: bson.D{{Key: "$ne", Value: true}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$lt", Value: maxAttempts}}}},
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$exists", Value: false}}}},
		}},
	}
	update := mongo.Pipeline{{{Key: "$set", Value: bson.D{
		{Key: "consumed", Value: bson.D{{Key: "$eq", Value: bson.A{"$code_hash", codeHash}}}},
		{Key: "attempts", Value: bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{"$code_hash", codeHash}}},
			bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}},
			bson.D{{Key: "$add", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}}, 1}}},
		}}}},
	}}}}
	var updated core.Code
	err := s.codes.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	valid := updated.Consumed
	if valid || updated.Attempts >= maxAttempts {
		_, err = s.codes.DeleteOne(ctx, bson.D{
			{Key: "service", Value: service},
			{Key: "owner", Value: owner},
			{Key: "generation", Value: updated.Generation},
		})
		if err != nil {
			if valid {
				slog.Error("validated code cleanup failed; consumed record will expire by TTL", "service", service, "owner", owner, "generation", updated.Generation, "error", err)
				return true, nil
			}
			return false, err
		}
	}
	return valid, nil
}

func (s *Store) Delete(ctx context.Context, service, owner string) (bool, error) {
	res, err := s.codes.DeleteOne(ctx, bson.D{{Key: "service", Value: service}, {Key: "owner", Value: owner}})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}

func (s *Store) DeleteGeneration(ctx context.Context, service, owner, generation string) (bool, error) {
	res, err := s.codes.DeleteOne(ctx, bson.D{
		{Key: "service", Value: service},
		{Key: "owner", Value: owner},
		{Key: "generation", Value: generation},
	})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}

func (s *Store) AcquireSendSlot(ctx context.Context, key string, now time.Time, cooldown time.Duration) (bool, time.Duration, error) {
	key = "cooldown:" + key
	for attempt := 0; attempt < 2; attempt++ {
		filter := bson.D{
			{Key: "_id", Value: key},
			{Key: "available_at", Value: bson.D{{Key: "$lte", Value: now}}},
		}
		update := bson.D{{Key: "$set", Value: bson.D{
			{Key: "available_at", Value: now.Add(cooldown)},
			{Key: "expires_at", Value: now.Add(cooldown + time.Hour)},
		}}}
		_, err := s.limits.UpdateOne(ctx, filter, update, options.UpdateOne().SetUpsert(true))
		if err == nil {
			return true, 0, nil
		}
		if !mongo.IsDuplicateKeyError(err) {
			return false, 0, err
		}

		var doc struct {
			AvailableAt time.Time `bson:"available_at"`
		}
		err = s.limits.FindOne(ctx, bson.D{{Key: "_id", Value: key}}).Decode(&doc)
		if errors.Is(err, mongo.ErrNoDocuments) {
			continue
		}
		if err != nil {
			return false, 0, err
		}
		retryAfter := doc.AvailableAt.Sub(now)
		if retryAfter <= 0 {
			continue
		}
		return false, retryAfter, nil
	}
	return false, time.Second, nil
}

func (s *Store) ReleaseSendSlot(ctx context.Context, key string, _ time.Time) error {
	_, err := s.limits.DeleteOne(ctx, bson.D{{Key: "_id", Value: "cooldown:" + key}})
	return err
}

func (s *Store) AllowRecipient(ctx context.Context, key string, now time.Time, window time.Duration, max int) (bool, error) {
	if window <= 0 {
		window = time.Hour
	}
	bucketStart := now.Truncate(window)
	bucketKey := fmt.Sprintf("rcpt:%s:%d", key, bucketStart.Unix())
	var doc struct {
		Count int `bson:"count"`
	}
	err := s.limits.FindOneAndUpdate(
		ctx,
		bson.D{{Key: "_id", Value: bucketKey}},
		bson.D{
			{Key: "$inc", Value: bson.D{{Key: "count", Value: 1}}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "expires_at", Value: bucketStart.Add(window + time.Hour)}}},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&doc)
	if err != nil {
		return false, err
	}
	return doc.Count <= max, nil
}

// AllowFixedWindow uses UTC-aligned fixed windows. This permits a brief burst
// of up to 2*max requests around a window boundary; that trade-off is acceptable
// for OTP validation and keeps the counter atomic and inexpensive.
func (s *Store) AllowFixedWindow(ctx context.Context, key string, now time.Time, window time.Duration, max int) (bool, time.Duration, error) {
	if window <= 0 {
		window = time.Minute
	}
	bucketStart := now.Truncate(window)
	bucketKey := fmt.Sprintf("fixed:%s:%d", key, bucketStart.Unix())
	var doc struct {
		Count int `bson:"count"`
	}
	err := s.limits.FindOneAndUpdate(
		ctx,
		bson.D{{Key: "_id", Value: bucketKey}},
		bson.D{
			{Key: "$inc", Value: bson.D{{Key: "count", Value: 1}}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "expires_at", Value: bucketStart.Add(window + time.Hour)}}},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&doc)
	if err != nil {
		return false, 0, err
	}
	if doc.Count <= max {
		return true, 0, nil
	}
	retryAfter := bucketStart.Add(window).Sub(now)
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	return false, retryAfter, nil
}

// ReleaseFixedWindow releases a previously reserved fixed-window unit. This
// is used when a validation attempt succeeds and should not count as a failure.
func (s *Store) ReleaseFixedWindow(ctx context.Context, key string, now time.Time, window time.Duration) error {
	if window <= 0 {
		window = time.Minute
	}
	bucketKey := fmt.Sprintf("fixed:%s:%d", key, now.Truncate(window).Unix())
	_, err := s.limits.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: bucketKey}, {Key: "count", Value: bson.D{{Key: "$gt", Value: 0}}}},
		bson.D{{Key: "$inc", Value: bson.D{{Key: "count", Value: -1}}}},
	)
	if err != nil {
		return err
	}
	_, err = s.limits.DeleteOne(ctx, bson.D{{Key: "_id", Value: bucketKey}, {Key: "count", Value: bson.D{{Key: "$lte", Value: 0}}}})
	return err
}

func (s *Store) CreateDelivery(ctx context.Context, d core.Delivery) error {
	_, err := s.deliveries.InsertOne(ctx, d)
	return err
}

func (s *Store) MarkDeliveryAccepted(ctx context.Context, id, providerMsgID string, now time.Time) error {
	set := bson.D{{Key: "updated_at", Value: now}}
	if providerMsgID != "" {
		set = append(set, bson.E{Key: "provider_message_id", Value: providerMsgID})
	}
	set = append(set, bson.E{Key: "status", Value: bson.D{{Key: "$cond", Value: bson.A{
		bson.D{{Key: "$eq", Value: bson.A{"$status", core.StatusPending}}},
		core.StatusAccepted,
		"$status",
	}}}})
	res, err := s.deliveries.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}}, mongo.Pipeline{{{Key: "$set", Value: set}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return core.ErrDeliveryNotFound
	}
	return nil
}

func (s *Store) MarkDeliveryFailed(ctx context.Context, id string, errorCode *int, now time.Time) error {
	set := bson.D{
		{Key: "status", Value: core.StatusFailed},
		{Key: "updated_at", Value: now},
	}
	if errorCode != nil {
		set = append(set, bson.E{Key: "error_code", Value: *errorCode})
	}
	res, err := s.deliveries.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}}, bson.D{{Key: "$set", Value: set}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return core.ErrDeliveryNotFound
	}
	return nil
}

func (s *Store) GetDelivery(ctx context.Context, service, id string) (core.Delivery, bool, error) {
	var d core.Delivery
	err := s.deliveries.FindOne(ctx, bson.D{{Key: "service", Value: service}, {Key: "_id", Value: id}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return core.Delivery{}, false, nil
	}
	if err != nil {
		return core.Delivery{}, false, err
	}
	return d, true, nil
}

func allowedPriorStatuses(next core.DeliveryStatus) []core.DeliveryStatus {
	switch next {
	case core.StatusSent:
		return []core.DeliveryStatus{core.StatusPending, core.StatusAccepted}
	case core.StatusDelivered:
		return []core.DeliveryStatus{core.StatusPending, core.StatusAccepted, core.StatusSent}
	case core.StatusRead:
		return []core.DeliveryStatus{core.StatusPending, core.StatusAccepted, core.StatusSent, core.StatusDelivered}
	case core.StatusFailed:
		return []core.DeliveryStatus{core.StatusPending, core.StatusAccepted, core.StatusSent}
	default:
		return nil
	}
}

func (s *Store) UpdateDeliveryStatusByProviderID(ctx context.Context, providerMsgID string, status core.DeliveryStatus, errorCode *int, now time.Time) (core.Delivery, bool, error) {
	allowed := allowedPriorStatuses(status)
	if len(allowed) == 0 {
		return core.Delivery{}, false, nil
	}
	filter := bson.D{
		{Key: "provider_message_id", Value: providerMsgID},
		{Key: "status", Value: bson.D{{Key: "$in", Value: allowed}}},
	}
	set := bson.D{
		{Key: "status", Value: status},
		{Key: "updated_at", Value: now},
	}
	if status == core.StatusFailed && errorCode != nil {
		set = append(set, bson.E{Key: "error_code", Value: *errorCode})
	}
	var updated core.Delivery
	err := s.deliveries.FindOneAndUpdate(
		ctx,
		filter,
		bson.D{{Key: "$set", Value: set}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if err == nil {
		return updated, true, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return core.Delivery{}, false, err
	}

	var existing core.Delivery
	findErr := s.deliveries.FindOne(ctx, bson.D{{Key: "provider_message_id", Value: providerMsgID}}).Decode(&existing)
	if errors.Is(findErr, mongo.ErrNoDocuments) {
		return core.Delivery{}, false, nil
	}
	if findErr != nil {
		return core.Delivery{}, false, findErr
	}
	return existing, false, nil
}

func (s *Store) MarkDeliveryReportedByProviderID(ctx context.Context, providerMsgID string, now time.Time) (core.Delivery, bool, error) {
	filter := bson.D{
		{Key: "provider_message_id", Value: providerMsgID},
		{Key: "status", Value: bson.D{{Key: "$ne", Value: core.StatusReported}}},
	}
	var updated core.Delivery
	err := s.deliveries.FindOneAndUpdate(
		ctx,
		filter,
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "status", Value: core.StatusReported},
			{Key: "updated_at", Value: now},
		}}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if err == nil {
		return updated, true, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return core.Delivery{}, false, err
	}

	var existing core.Delivery
	findErr := s.deliveries.FindOne(ctx, bson.D{{Key: "provider_message_id", Value: providerMsgID}}).Decode(&existing)
	if errors.Is(findErr, mongo.ErrNoDocuments) {
		return core.Delivery{}, false, nil
	}
	if findErr != nil {
		return core.Delivery{}, false, findErr
	}
	return existing, false, nil
}

func (s *Store) GetDeliveryByID(ctx context.Context, id string) (core.Delivery, bool, error) {
	var d core.Delivery
	err := s.deliveries.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return core.Delivery{}, false, nil
	}
	if err != nil {
		return core.Delivery{}, false, err
	}
	return d, true, nil
}

func (s *Store) ListDeliveries(ctx context.Context, filter core.DeliveryFilter) (core.DeliveryPage, error) {
	query := bson.D{}
	if filter.Service != "" {
		query = append(query, bson.E{Key: "service", Value: filter.Service})
	}
	if filter.Channel != "" {
		query = append(query, bson.E{Key: "channel", Value: filter.Channel})
	}
	if filter.Status != "" {
		query = append(query, bson.E{Key: "status", Value: filter.Status})
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		query = append(query, bson.E{Key: "_id", Value: q})
	}

	total, err := s.deliveries.CountDocuments(ctx, query)
	if err != nil {
		return core.DeliveryPage{}, err
	}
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
	skip := int64((page - 1) * pageSize)
	opts := options.Find().
		SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
		SetSkip(skip).
		SetLimit(int64(pageSize))

	cur, err := s.deliveries.Find(ctx, query, opts)
	if err != nil {
		return core.DeliveryPage{}, err
	}
	defer cur.Close(ctx)

	var items []core.Delivery
	if err := cur.All(ctx, &items); err != nil {
		return core.DeliveryPage{}, err
	}
	return core.DeliveryPage{
		Items:      items,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	}, nil
}

func (s *Store) SummarizeDeliveries(ctx context.Context, recentFailLimit int) (core.DeliverySummary, error) {
	sum := core.DeliverySummary{
		ByStatus: make(map[core.DeliveryStatus]int64),
	}

	cur, err := s.deliveries.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$status"},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}},
		}}},
	})
	if err != nil {
		return core.DeliverySummary{}, err
	}
	defer cur.Close(ctx)

	for cur.Next(ctx) {
		var row struct {
			Status core.DeliveryStatus `bson:"_id"`
			Count  int64               `bson:"count"`
		}
		if err := cur.Decode(&row); err != nil {
			return core.DeliverySummary{}, err
		}
		sum.ByStatus[row.Status] = row.Count
		sum.Total += row.Count
	}
	if err := cur.Err(); err != nil {
		return core.DeliverySummary{}, err
	}

	if recentFailLimit < 1 {
		recentFailLimit = 10
	}
	failCur, err := s.deliveries.Find(
		ctx,
		bson.D{{Key: "status", Value: bson.D{{Key: "$in", Value: bson.A{core.StatusFailed, core.StatusReported}}}}},
		options.Find().SetSort(bson.D{{Key: "updated_at", Value: -1}}).SetLimit(int64(recentFailLimit)),
	)
	if err != nil {
		return core.DeliverySummary{}, err
	}
	defer failCur.Close(ctx)

	if err := failCur.All(ctx, &sum.RecentFails); err != nil {
		return core.DeliverySummary{}, err
	}
	return sum, nil
}
