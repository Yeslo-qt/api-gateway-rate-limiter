package limiter

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrEmptyIdentity is returned when a client identity cannot be determined.
	ErrEmptyIdentity = errors.New("limiter: client identity is empty")
	// ErrInvalidPolicy is returned when bucket parameters are not valid.
	ErrInvalidPolicy = errors.New("limiter: invalid bucket policy")
	// ErrNilRepository is returned when the service is created without storage.
	ErrNilRepository = errors.New("limiter: repository is nil")
)

// Policy describes the token bucket parameters.
type Policy struct {
	// Capacity is the maximum number of tokens in a bucket.
	Capacity int64
	// RefillRate is the number of tokens added per second.
	RefillRate float64
}

// Decision is the business result of a rate limit check.
type Decision struct {
	Allowed    bool
	Limit      int64
	Remaining  int64
	RetryAfter time.Duration
}

// TakeParams is the storage-level input for an atomic token consumption.
type TakeParams struct {
	Capacity   int64
	RefillRate float64
	Now        time.Time
	TTL        time.Duration
}

// Consumption is the raw result returned by a limiter repository.
type Consumption struct {
	Allowed    bool
	Remaining  int64
	RetryAfter time.Duration
}

// Repository persists token bucket state.
type Repository interface {
	Take(ctx context.Context, key string, params TakeParams) (Consumption, error)
}
