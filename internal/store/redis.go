package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

const slotPubSubChannel = "godriving:slot_batches"

// releaseClaimScript safely deletes a lock key only if its value matches the owner userID.
var releaseClaimScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

type RedisCache struct {
	client *redis.Client
}

func NewRedis(ctx context.Context, redisURL string) (*RedisCache, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	client := redis.NewClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &RedisCache{client: client}, nil
}

func (r *RedisCache) Close() error {
	return r.client.Close()
}

func slotsKey(category string, orgID int) string {
	return fmt.Sprintf("godriving:slots:%s:%d", category, orgID)
}

func scannedAtKey(category string, orgID int) string {
	return fmt.Sprintf("godriving:scanned:%s:%d", category, orgID)
}

func scanLockKey(category string, orgID int) string {
	return fmt.Sprintf("godriving:scanlock:%s:%d", category, orgID)
}

func claimLockKey(slotKey string) string {
	return fmt.Sprintf("godriving:claim:%s", slotKey)
}

func attemptedKey(slotKey string, userID int64) string {
	return fmt.Sprintf("godriving:attempted:%s:%d", slotKey, userID)
}

func notifiedKey(userID int64, slotKey string) string {
	return fmt.Sprintf("godriving:notified:%d:%s", userID, slotKey)
}

func (r *RedisCache) SaveSlots(ctx context.Context, category string, orgID int, slots []domain.Slot, ttl time.Duration) error {
	data, err := json.Marshal(slots)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, slotsKey(category, orgID), data, ttl).Err()
}

func (r *RedisCache) GetSlots(ctx context.Context, category string, orgID int) ([]domain.Slot, error) {
	raw, err := r.client.Get(ctx, slotsKey(category, orgID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var slots []domain.Slot
	if err := json.Unmarshal(raw, &slots); err != nil {
		return nil, err
	}
	return slots, nil
}

func (r *RedisCache) ListAllCachedSlots(ctx context.Context) ([]domain.Slot, error) {
	var all []domain.Slot
	iter := r.client.Scan(ctx, 0, "godriving:slots:*", 200).Iterator()
	for iter.Next(ctx) {
		raw, err := r.client.Get(ctx, iter.Val()).Bytes()
		if err != nil {
			continue
		}
		var batch []domain.Slot
		if err := json.Unmarshal(raw, &batch); err == nil {
			all = append(all, batch...)
		}
	}
	if err := iter.Err(); err != nil {
		return nil, err
	}
	return all, nil
}

func (r *RedisCache) LastScannedAt(ctx context.Context, category string, orgID int) (time.Time, error) {
	val, err := r.client.Get(ctx, scannedAtKey(category, orgID)).Result()
	if errors.Is(err, redis.Nil) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	sec, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return time.Time{}, nil
	}
	return time.Unix(sec, 0), nil
}

func (r *RedisCache) MarkScanned(ctx context.Context, category string, orgID int, at time.Time) error {
	return r.client.Set(ctx, scannedAtKey(category, orgID), at.Unix(), 24*time.Hour).Err()
}

func (r *RedisCache) TryAcquireScanJobLock(ctx context.Context, category string, orgID int, ttl time.Duration) (bool, error) {
	return r.client.SetNX(ctx, scanLockKey(category, orgID), "1", ttl).Result()
}

func (r *RedisCache) TryClaimSlot(ctx context.Context, slotKey string, userID int64, ttl time.Duration) (bool, error) {
	return r.client.SetNX(ctx, claimLockKey(slotKey), strconv.FormatInt(userID, 10), ttl).Result()
}

func (r *RedisCache) ReleaseSlotClaim(ctx context.Context, slotKey string, userID int64) error {
	return releaseClaimScript.Run(ctx, r.client, []string{claimLockKey(slotKey)}, strconv.FormatInt(userID, 10)).Err()
}

func (r *RedisCache) MarkSlotAttemptedByUser(ctx context.Context, slotKey string, userID int64, ttl time.Duration) error {
	return r.client.Set(ctx, attemptedKey(slotKey, userID), "1", ttl).Err()
}

func (r *RedisCache) HasUserAttemptedSlot(ctx context.Context, slotKey string, userID int64) (bool, error) {
	n, err := r.client.Exists(ctx, attemptedKey(slotKey, userID)).Result()
	return n > 0, err
}

func (r *RedisCache) MarkNotified(ctx context.Context, userID int64, slotKey string, ttl time.Duration) (bool, error) {
	return r.client.SetNX(ctx, notifiedKey(userID, slotKey), "1", ttl).Result()
}

func (r *RedisCache) PublishSlotBatch(ctx context.Context, payload []byte) error {
	return r.client.Publish(ctx, slotPubSubChannel, payload).Err()
}

func (r *RedisCache) SubscribeSlotBatches(ctx context.Context, handler func([]byte)) error {
	pubsub := r.client.Subscribe(ctx, slotPubSubChannel)
	defer pubsub.Close()

	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			handler([]byte(msg.Payload))
		}
	}
}
