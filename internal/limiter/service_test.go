package limiter

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

type takeCall struct {
	key    string
	params TakeParams
}

type fakeRepository struct {
	mu     sync.Mutex
	calls  []takeCall
	result Consumption
	err    error
}

func (f *fakeRepository) Take(_ context.Context, key string, params TakeParams) (Consumption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, takeCall{key: key, params: params})
	return f.result, f.err
}

func (f *fakeRepository) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeRepository) lastCall(t *testing.T) takeCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("repository was not called")
	}
	return f.calls[len(f.calls)-1]
}

func TestServiceAllowAllowed(t *testing.T) {
	fixedNow := time.Date(2026, 12, 21, 12, 30, 0, 0, time.UTC)
	repo := &fakeRepository{result: Consumption{Allowed: true, Remaining: 9}}

	service, err := NewService(repo, Policy{Capacity: 10, RefillRate: 2})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	service.now = func() time.Time { return fixedNow }

	decision, err := service.Allow(context.Background(), "api-key:secret")
	if err != nil {
		t.Fatalf("Allow() error = %v", err)
	}

	if !decision.Allowed {
		t.Error("decision.Allowed = false, want true")
	}
	if decision.Limit != 10 {
		t.Errorf("decision.Limit = %d, want 10", decision.Limit)
	}
	if decision.Remaining != 9 {
		t.Errorf("decision.Remaining = %d, want 9", decision.Remaining)
	}
	if decision.RetryAfter != 0 {
		t.Errorf("decision.RetryAfter = %v, want 0", decision.RetryAfter)
	}

	call := repo.lastCall(t)
	if want := BucketKey("api-key:secret"); call.key != want {
		t.Errorf("repository key = %q, want %q", call.key, want)
	}
	if call.params.Capacity != 10 {
		t.Errorf("params.Capacity = %d, want 10", call.params.Capacity)
	}
	if call.params.RefillRate != 2 {
		t.Errorf("params.RefillRate = %v, want 2", call.params.RefillRate)
	}
	if !call.params.Now.Equal(fixedNow) {
		t.Errorf("params.Now = %v, want %v", call.params.Now, fixedNow)
	}
	if call.params.TTL != time.Minute {
		t.Errorf("params.TTL = %v, want 1m (minimum TTL)", call.params.TTL)
	}
}

func TestServiceAllowDenied(t *testing.T) {
	repo := &fakeRepository{result: Consumption{
		Allowed:    false,
		Remaining:  0,
		RetryAfter: 1500 * time.Millisecond,
	}}

	service, err := NewService(repo, Policy{Capacity: 5, RefillRate: 0.5})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	decision, err := service.Allow(context.Background(), "ip:192.0.2.1")
	if err != nil {
		t.Fatalf("Allow() error = %v", err)
	}
	if decision.Allowed {
		t.Error("decision.Allowed = true, want false")
	}
	if decision.Limit != 5 {
		t.Errorf("decision.Limit = %d, want 5", decision.Limit)
	}
	if decision.Remaining != 0 {
		t.Errorf("decision.Remaining = %d, want 0", decision.Remaining)
	}
	if decision.RetryAfter != 1500*time.Millisecond {
		t.Errorf("decision.RetryAfter = %v, want 1.5s", decision.RetryAfter)
	}
}

func TestServiceNormalizesConsumption(t *testing.T) {
	tests := []struct {
		name          string
		result        Consumption
		wantRemaining int64
		wantRetry     time.Duration
	}{
		{
			name:          "negative remaining is clamped",
			result:        Consumption{Allowed: false, Remaining: -4, RetryAfter: -time.Second},
			wantRemaining: 0,
			wantRetry:     0,
		},
		{
			name:          "remaining above limit is clamped",
			result:        Consumption{Allowed: true, Remaining: 100},
			wantRemaining: 10,
			wantRetry:     0,
		},
		{
			name:          "retry after is ignored for allowed requests",
			result:        Consumption{Allowed: true, Remaining: 3, RetryAfter: time.Second},
			wantRemaining: 3,
			wantRetry:     0,
		},
		{
			name:          "excessive retry after is capped",
			result:        Consumption{Allowed: false, Remaining: 0, RetryAfter: 500 * 24 * time.Hour},
			wantRemaining: 0,
			wantRetry:     maxRetryAfter,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{result: tt.result}
			service, err := NewService(repo, Policy{Capacity: 10, RefillRate: 1})
			if err != nil {
				t.Fatalf("NewService() error = %v", err)
			}

			decision, err := service.Allow(context.Background(), "ip:192.0.2.1")
			if err != nil {
				t.Fatalf("Allow() error = %v", err)
			}
			if decision.Remaining != tt.wantRemaining {
				t.Errorf("decision.Remaining = %d, want %d", decision.Remaining, tt.wantRemaining)
			}
			if decision.RetryAfter != tt.wantRetry {
				t.Errorf("decision.RetryAfter = %v, want %v", decision.RetryAfter, tt.wantRetry)
			}
		})
	}
}

func TestServiceAllowRepositoryError(t *testing.T) {
	boom := errors.New("redis is down")
	repo := &fakeRepository{err: boom}
	service, err := NewService(repo, Policy{Capacity: 10, RefillRate: 1})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	decision, err := service.Allow(context.Background(), "ip:192.0.2.1")
	if !errors.Is(err, boom) {
		t.Fatalf("Allow() error = %v, want wrapped %v", err, boom)
	}
	if decision != (Decision{}) {
		t.Errorf("Allow() decision = %+v, want zero value on error", decision)
	}
}

func TestServiceAllowRejectsEmptyIdentity(t *testing.T) {
	repo := &fakeRepository{result: Consumption{Allowed: true, Remaining: 9}}
	service, err := NewService(repo, Policy{Capacity: 10, RefillRate: 1})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	for _, identity := range []string{"", "   ", "\t\n"} {
		decision, err := service.Allow(context.Background(), identity)
		if !errors.Is(err, ErrEmptyIdentity) {
			t.Errorf("Allow(%q) error = %v, want %v", identity, err, ErrEmptyIdentity)
		}
		if decision != (Decision{}) {
			t.Errorf("Allow(%q) decision = %+v, want zero value", identity, decision)
		}
	}
	if got := repo.callCount(); got != 0 {
		t.Errorf("repository calls = %d, want 0", got)
	}
}

func TestNewServiceValidation(t *testing.T) {
	validRepo := &fakeRepository{}

	if _, err := NewService(nil, Policy{Capacity: 1, RefillRate: 1}); !errors.Is(err, ErrNilRepository) {
		t.Errorf("NewService(nil repo) error = %v, want %v", err, ErrNilRepository)
	}

	tests := []struct {
		name   string
		policy Policy
	}{
		{name: "zero capacity", policy: Policy{Capacity: 0, RefillRate: 1}},
		{name: "negative capacity", policy: Policy{Capacity: -1, RefillRate: 1}},
		{name: "zero refill rate", policy: Policy{Capacity: 1, RefillRate: 0}},
		{name: "negative refill rate", policy: Policy{Capacity: 1, RefillRate: -1}},
		{name: "NaN refill rate", policy: Policy{Capacity: 1, RefillRate: math.NaN()}},
		{name: "infinite refill rate", policy: Policy{Capacity: 1, RefillRate: math.Inf(1)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewService(validRepo, tt.policy); !errors.Is(err, ErrInvalidPolicy) {
				t.Errorf("NewService() error = %v, want %v", err, ErrInvalidPolicy)
			}
		})
	}
}

func TestServiceTTLCalculation(t *testing.T) {
	tests := []struct {
		name   string
		policy Policy
		want   time.Duration
	}{
		{name: "full refill below minimum uses one minute", policy: Policy{Capacity: 10, RefillRate: 2}, want: time.Minute},
		{name: "full refill above minimum", policy: Policy{Capacity: 100, RefillRate: 1}, want: 100 * time.Second},
		{name: "fractional full refill is rounded up", policy: Policy{Capacity: 1000, RefillRate: 3}, want: 333334 * time.Millisecond},
		{name: "tiny refill rate is capped", policy: Policy{Capacity: 10, RefillRate: 1e-9}, want: maxBucketTTL},
		{name: "huge refill rate hits minimum", policy: Policy{Capacity: 10, RefillRate: 1e9}, want: time.Minute},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, err := NewService(&fakeRepository{}, tt.policy)
			if err != nil {
				t.Fatalf("NewService() error = %v", err)
			}
			if service.ttl != tt.want {
				t.Errorf("service.ttl = %v, want %v", service.ttl, tt.want)
			}
		})
	}
}

func TestBucketKey(t *testing.T) {
	first := BucketKey("api-key:secret-value")
	second := BucketKey("api-key:secret-value")
	other := BucketKey("ip:192.0.2.1")

	if first != second {
		t.Errorf("BucketKey() is not deterministic: %q != %q", first, second)
	}
	if first == other {
		t.Errorf("BucketKey() collided for different identities: %q", first)
	}
	if !strings.HasPrefix(first, bucketKeyPrefix) {
		t.Errorf("BucketKey() = %q, want prefix %q", first, bucketKeyPrefix)
	}
	if got, want := len(first), len(bucketKeyPrefix)+64; got != want {
		t.Errorf("len(BucketKey()) = %d, want %d", got, want)
	}
	if strings.Contains(first, "secret-value") {
		t.Errorf("BucketKey() leaks raw identity: %q", first)
	}
}
