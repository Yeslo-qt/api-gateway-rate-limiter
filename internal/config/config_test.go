package config

import (
	"strings"
	"testing"
)

func lookupFrom(values map[string]string) LookupFunc {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func TestLoadFromDefaults(t *testing.T) {
	cfg, err := LoadFrom(lookupFrom(nil))
	if err != nil {
		t.Fatalf("LoadFrom() error = %v", err)
	}
	if cfg.Port != "8080" {
		t.Errorf("Port = %q, want 8080", cfg.Port)
	}
	if cfg.RedisAddr != "localhost:6379" {
		t.Errorf("RedisAddr = %q, want localhost:6379", cfg.RedisAddr)
	}
	if cfg.RateLimitCapacity != 10 {
		t.Errorf("RateLimitCapacity = %d, want 10", cfg.RateLimitCapacity)
	}
	if cfg.RateLimitRefillRate != 1 {
		t.Errorf("RateLimitRefillRate = %v, want 1", cfg.RateLimitRefillRate)
	}
	if cfg.UpstreamURL == nil || cfg.UpstreamURL.String() != "http://localhost:8081" {
		t.Errorf("UpstreamURL = %v, want http://localhost:8081", cfg.UpstreamURL)
	}
}

func TestLoadFromOverrides(t *testing.T) {
	cfg, err := LoadFrom(lookupFrom(map[string]string{
		"PORT":                   "9090",
		"REDIS_ADDR":             "redis:6379",
		"RATE_LIMIT_CAPACITY":    "25",
		"RATE_LIMIT_REFILL_RATE": "2.5",
		"UPSTREAM_URL":           "https://upstream.internal:8443/base",
	}))
	if err != nil {
		t.Fatalf("LoadFrom() error = %v", err)
	}
	if cfg.Port != "9090" {
		t.Errorf("Port = %q, want 9090", cfg.Port)
	}
	if cfg.RedisAddr != "redis:6379" {
		t.Errorf("RedisAddr = %q, want redis:6379", cfg.RedisAddr)
	}
	if cfg.RateLimitCapacity != 25 {
		t.Errorf("RateLimitCapacity = %d, want 25", cfg.RateLimitCapacity)
	}
	if cfg.RateLimitRefillRate != 2.5 {
		t.Errorf("RateLimitRefillRate = %v, want 2.5", cfg.RateLimitRefillRate)
	}
	if cfg.UpstreamURL == nil || cfg.UpstreamURL.String() != "https://upstream.internal:8443/base" {
		t.Errorf("UpstreamURL = %v, want https://upstream.internal:8443/base", cfg.UpstreamURL)
	}
}

func TestLoadFromBlankValuesFallBackToDefaults(t *testing.T) {
	cfg, err := LoadFrom(lookupFrom(map[string]string{
		"PORT":                   "  ",
		"RATE_LIMIT_CAPACITY":    "",
		"RATE_LIMIT_REFILL_RATE": " ",
		"UPSTREAM_URL":           "",
	}))
	if err != nil {
		t.Fatalf("LoadFrom() error = %v", err)
	}
	if cfg.Port != "8080" || cfg.RateLimitCapacity != 10 || cfg.RateLimitRefillRate != 1 {
		t.Errorf("blank values did not fall back to defaults: %+v", cfg)
	}
	if cfg.UpstreamURL.String() != "http://localhost:8081" {
		t.Errorf("UpstreamURL = %v, want default", cfg.UpstreamURL)
	}
}

func TestLoadFromInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantKey string
	}{
		{name: "port zero", env: map[string]string{"PORT": "0"}, wantKey: "PORT"},
		{name: "port too large", env: map[string]string{"PORT": "65536"}, wantKey: "PORT"},
		{name: "port not a number", env: map[string]string{"PORT": "http"}, wantKey: "PORT"},
		{name: "capacity zero", env: map[string]string{"RATE_LIMIT_CAPACITY": "0"}, wantKey: "RATE_LIMIT_CAPACITY"},
		{name: "capacity negative", env: map[string]string{"RATE_LIMIT_CAPACITY": "-5"}, wantKey: "RATE_LIMIT_CAPACITY"},
		{name: "capacity float", env: map[string]string{"RATE_LIMIT_CAPACITY": "1.5"}, wantKey: "RATE_LIMIT_CAPACITY"},
		{name: "refill zero", env: map[string]string{"RATE_LIMIT_REFILL_RATE": "0"}, wantKey: "RATE_LIMIT_REFILL_RATE"},
		{name: "refill negative", env: map[string]string{"RATE_LIMIT_REFILL_RATE": "-1"}, wantKey: "RATE_LIMIT_REFILL_RATE"},
		{name: "refill NaN", env: map[string]string{"RATE_LIMIT_REFILL_RATE": "NaN"}, wantKey: "RATE_LIMIT_REFILL_RATE"},
		{name: "refill Inf", env: map[string]string{"RATE_LIMIT_REFILL_RATE": "+Inf"}, wantKey: "RATE_LIMIT_REFILL_RATE"},
		{name: "refill not a number", env: map[string]string{"RATE_LIMIT_REFILL_RATE": "fast"}, wantKey: "RATE_LIMIT_REFILL_RATE"},
		{name: "upstream wrong scheme", env: map[string]string{"UPSTREAM_URL": "ftp://example.com"}, wantKey: "UPSTREAM_URL"},
		{name: "upstream missing scheme", env: map[string]string{"UPSTREAM_URL": "localhost:8081"}, wantKey: "UPSTREAM_URL"},
		{name: "upstream missing host", env: map[string]string{"UPSTREAM_URL": "http://"}, wantKey: "UPSTREAM_URL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadFrom(lookupFrom(tt.env))
			if err == nil {
				t.Fatalf("LoadFrom() error = nil, want error mentioning %s", tt.wantKey)
			}
			if !strings.Contains(err.Error(), tt.wantKey) {
				t.Errorf("LoadFrom() error = %q, want it to mention %s", err, tt.wantKey)
			}
		})
	}
}
