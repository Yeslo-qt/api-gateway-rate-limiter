package limiter

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisRepository stores token bucket state in Redis and executes the
// consumption script atomically.
type RedisRepository struct {
	client *redis.Client
	script *redis.Script
}

// NewRedisRepository creates a Redis-backed limiter repository.
func NewRedisRepository(client *redis.Client) *RedisRepository {
	return &RedisRepository{
		client: client,
		script: redis.NewScript(tokenBucketLua),
	}
}

// Take atomically refills and consumes one token from the bucket.
func (r *RedisRepository) Take(ctx context.Context, key string, params TakeParams) (Consumption, error) {
	if r == nil || r.client == nil {
		return Consumption{}, fmt.Errorf("redis limiter repository: client is nil")
	}

	raw, err := r.script.Run(
		ctx,
		r.client,
		[]string{key},
		params.Capacity,
		params.RefillRate,
		params.Now.UnixMilli(),
		params.TTL.Milliseconds(),
	).Slice()
	if err != nil {
		return Consumption{}, fmt.Errorf("redis limiter repository: run token bucket script: %w", err)
	}
	if len(raw) != 3 {
		return Consumption{}, fmt.Errorf("redis limiter repository: expected 3 values, got %d", len(raw))
	}

	allowed, err := scriptInt64(raw[0])
	if err != nil {
		return Consumption{}, fmt.Errorf("redis limiter repository: decode allowed: %w", err)
	}
	remaining, err := scriptInt64(raw[1])
	if err != nil {
		return Consumption{}, fmt.Errorf("redis limiter repository: decode remaining: %w", err)
	}
	retryMS, err := scriptInt64(raw[2])
	if err != nil {
		return Consumption{}, fmt.Errorf("redis limiter repository: decode retry_after: %w", err)
	}
	if retryMS < 0 {
		retryMS = 0
	}

	return Consumption{
		Allowed:    allowed == 1,
		Remaining:  remaining,
		RetryAfter: time.Duration(retryMS) * time.Millisecond,
	}, nil
}

func scriptInt64(value any) (int64, error) {
	switch v := value.(type) {
	case int64:
		return v, nil
	case int:
		return int64(v), nil
	case uint64:
		return int64(v), nil
	case float64:
		return int64(v), nil
	case string:
		return strconv.ParseInt(v, 10, 64)
	case []byte:
		return strconv.ParseInt(string(v), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected value type %T", value)
	}
}
