package gateway

import (
	"context"

	"github.com/redis/go-redis/v9"
)

// Token bucket kept in Redis so that every gateway replica shares the same limit.
var bucket = redis.NewScript(`
local rate, burst = tonumber(ARGV[1]), tonumber(ARGV[2])
local t = redis.call('TIME')
local now = tonumber(t[1]) + tonumber(t[2]) / 1000000
local v = redis.call('HMGET', KEYS[1], 'tokens', 'at')
local tokens = tonumber(v[1]) or burst
local at = tonumber(v[2]) or now
tokens = math.min(burst, tokens + (now - at) * rate)
local ok = 0
if tokens >= 1 then tokens = tokens - 1; ok = 1 end
redis.call('HSET', KEYS[1], 'tokens', tostring(tokens), 'at', tostring(now))
redis.call('EXPIRE', KEYS[1], math.ceil(burst / rate) + 1)
return ok`)

// allow fails open: if Redis is down, Postgres and the per-item limiter still protect the system.
func (g *Gateway) allow(ctx context.Context, key string, rate, burst int) bool {
	n, err := bucket.Run(ctx, g.RDB, []string{"rl:" + key}, rate, burst).Int()
	return err != nil || n == 1
}
