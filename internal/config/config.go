package config

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	defaultPort              = "8080"
	defaultRedisAddr         = "localhost:6379"
	defaultRateLimitCapacity = int64(10)
	defaultRefillRate        = 1.0
	defaultUpstreamURL       = "http://localhost:8081"
)

// Config contains the runtime configuration of the gateway.
type Config struct {
	Port                string
	RedisAddr           string
	RateLimitCapacity   int64
	RateLimitRefillRate float64
	UpstreamURL         *url.URL
}

// LookupFunc matches os.LookupEnv and is injectable for tests.
type LookupFunc func(key string) (string, bool)

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads and validates configuration using the provided lookup function.
func LoadFrom(lookup LookupFunc) (Config, error) {
	portValue := envOrDefault(lookup, "PORT", defaultPort)
	port, err := strconv.Atoi(portValue)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("config: PORT must be an integer between 1 and 65535, got %q", portValue)
	}

	redisAddr := envOrDefault(lookup, "REDIS_ADDR", defaultRedisAddr)

	capacityValue := envOrDefault(lookup, "RATE_LIMIT_CAPACITY", strconv.FormatInt(defaultRateLimitCapacity, 10))
	capacity, err := strconv.ParseInt(capacityValue, 10, 64)
	if err != nil || capacity <= 0 {
		return Config{}, fmt.Errorf("config: RATE_LIMIT_CAPACITY must be a positive integer, got %q", capacityValue)
	}

	refillValue := envOrDefault(lookup, "RATE_LIMIT_REFILL_RATE", strconv.FormatFloat(defaultRefillRate, 'f', -1, 64))
	refillRate, err := strconv.ParseFloat(refillValue, 64)
	if err != nil || refillRate <= 0 || math.IsNaN(refillRate) || math.IsInf(refillRate, 0) {
		return Config{}, fmt.Errorf("config: RATE_LIMIT_REFILL_RATE must be a positive finite number, got %q", refillValue)
	}

	upstreamValue := envOrDefault(lookup, "UPSTREAM_URL", defaultUpstreamURL)
	upstreamURL, err := url.Parse(upstreamValue)
	if err != nil || upstreamURL.Host == "" || (upstreamURL.Scheme != "http" && upstreamURL.Scheme != "https") {
		return Config{}, fmt.Errorf("config: UPSTREAM_URL must be an absolute http(s) URL, got %q", upstreamValue)
	}

	return Config{
		Port:                strconv.Itoa(port),
		RedisAddr:           redisAddr,
		RateLimitCapacity:   capacity,
		RateLimitRefillRate: refillRate,
		UpstreamURL:         upstreamURL,
	}, nil
}

func envOrDefault(lookup LookupFunc, key, fallback string) string {
	if value, ok := lookup(key); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}
