package limiter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	bucketKeyPrefix = "ratelimit:v1:"
	minBucketTTL    = time.Minute
	maxBucketTTL    = 30 * 24 * time.Hour
	maxRetryAfter   = 365 * 24 * time.Hour
)

// Service contains rate limiter business rules: policy validation, bucket key
// derivation, TTL calculation and mapping storage results to decisions.
type Service struct {
	repository Repository
	policy     Policy
	ttl        time.Duration
	now        func() time.Time
}

// NewService creates a rate limiter service.
func NewService(repository Repository, policy Policy) (*Service, error) {
	if repository == nil {
		return nil, ErrNilRepository
	}
	if policy.Capacity <= 0 {
		return nil, fmt.Errorf("%w: capacity must be positive, got %d", ErrInvalidPolicy, policy.Capacity)
	}
	if policy.RefillRate <= 0 || math.IsNaN(policy.RefillRate) || math.IsInf(policy.RefillRate, 0) {
		return nil, fmt.Errorf("%w: refill rate must be a positive finite number, got %v", ErrInvalidPolicy, policy.RefillRate)
	}

	return &Service{
		repository: repository,
		policy:     policy,
		ttl:        calculateTTL(policy),
		now:        time.Now,
	}, nil
}

// Allow checks whether the client identified by identity may perform a request.
func (s *Service) Allow(ctx context.Context, identity string) (Decision, error) {
	if strings.TrimSpace(identity) == "" {
		return Decision{}, ErrEmptyIdentity
	}

	consumption, err := s.repository.Take(ctx, BucketKey(identity), TakeParams{
		Capacity:   s.policy.Capacity,
		RefillRate: s.policy.RefillRate,
		Now:        s.now().UTC(),
		TTL:        s.ttl,
	})
	if err != nil {
		return Decision{}, fmt.Errorf("limiter: consume token: %w", err)
	}

	remaining := consumption.Remaining
	if remaining < 0 {
		remaining = 0
	}
	if remaining > s.policy.Capacity {
		remaining = s.policy.Capacity
	}

	retryAfter := time.Duration(0)
	if !consumption.Allowed {
		retryAfter = consumption.RetryAfter
		if retryAfter < 0 {
			retryAfter = 0
		}
		if retryAfter > maxRetryAfter {
			retryAfter = maxRetryAfter
		}
	}

	return Decision{
		Allowed:    consumption.Allowed,
		Limit:      s.policy.Capacity,
		Remaining:  remaining,
		RetryAfter: retryAfter,
	}, nil
}

// BucketKey derives a fixed-length Redis key from a client identity without
// storing raw API keys or IP addresses in Redis key names.
func BucketKey(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return bucketKeyPrefix + hex.EncodeToString(sum[:])
}

func calculateTTL(policy Policy) time.Duration {
	ms := math.Ceil(float64(policy.Capacity) / policy.RefillRate * 1000)
	switch {
	case math.IsNaN(ms), math.IsInf(ms, 0), ms > float64(maxBucketTTL/time.Millisecond):
		return maxBucketTTL
	case ms < float64(minBucketTTL/time.Millisecond):
		return minBucketTTL
	default:
		return time.Duration(ms) * time.Millisecond
	}
}
