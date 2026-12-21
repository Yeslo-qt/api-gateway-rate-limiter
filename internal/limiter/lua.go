package limiter

// tokenBucketLua implements an atomic token bucket in Redis.
//
// KEYS[1] - bucket key.
// ARGV[1] - capacity (tokens).
// ARGV[2] - refill rate (tokens per second).
// ARGV[3] - current time in Unix milliseconds.
// ARGV[4] - key TTL in milliseconds.
//
// Returns {allowed, remaining, retry_after_ms}.
const tokenBucketLua = `
local key = KEYS[1]
local capacity = tonumber(ARGV[1])
local refill_rate = tonumber(ARGV[2])
local now_ms = tonumber(ARGV[3])
local ttl_ms = tonumber(ARGV[4])

local values = redis.call("HMGET", key, "tokens", "last_refill")
local tokens = tonumber(values[1])
local last_refill = tonumber(values[2])

if tokens == nil or last_refill == nil then
    tokens = capacity
    last_refill = now_ms
else
    local elapsed = now_ms - last_refill
    if elapsed > 0 then
        tokens = math.min(capacity, tokens + (elapsed / 1000.0) * refill_rate)
    end
    last_refill = now_ms
end

local allowed = 0
local retry_ms = 0

if tokens >= 1 then
    tokens = tokens - 1
    allowed = 1
else
    local missing = 1 - tokens
    retry_ms = math.ceil((missing / refill_rate) * 1000)
end

redis.call("HSET", key, "tokens", tostring(tokens), "last_refill", tostring(last_refill))
redis.call("PEXPIRE", key, ttl_ms)

local remaining = math.floor(tokens)
if remaining < 0 then
    remaining = 0
end

return {allowed, remaining, retry_ms}
`
