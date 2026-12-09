package api

import (
	"math"
	"sync"
	"time"
)

const (
	rateLimiterMaxBuckets = 4096
	rateLimiterIdleTTL    = 15 * time.Minute
	rateLimiterFullRetry  = 60
)

type tokenBucket struct {
	tokens   float64
	lastRef  time.Time
	lastSeen time.Time
}

// rateLimiter is a bounded-memory per-key token bucket rate limiter.
type rateLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	buckets map[string]*tokenBucket
	nowFunc func() time.Time
}

func newRateLimiter(rpm, burst int) *rateLimiter {
	if rpm <= 0 {
		return nil
	}
	if burst <= 0 {
		burst = rpm
	}
	return &rateLimiter{
		rate:    float64(rpm) / 60.0,
		burst:   float64(burst),
		buckets: make(map[string]*tokenBucket),
		nowFunc: time.Now,
	}
}

// Allow consumes one token for key if available; otherwise returns (false, retryAfterSeconds).
func (rl *rateLimiter) Allow(key string) (bool, int) {
	if rl == nil || key == "" {
		return true, 0
	}
	now := rl.nowFunc()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(key) > 128 {
		return false, rateLimiterFullRetry
	}
	b, ok := rl.buckets[key]
	if !ok && len(rl.buckets) >= rateLimiterMaxBuckets {
		cutoff := now.Add(-rateLimiterIdleTTL)
		for k, b := range rl.buckets {
			if b.lastSeen.Before(cutoff) {
				delete(rl.buckets, k)
			}
		}
		if len(rl.buckets) >= rateLimiterMaxBuckets {
			return false, rateLimiterFullRetry
		}
	}

	if !ok {
		b = &tokenBucket{tokens: rl.burst, lastRef: now, lastSeen: now}
		rl.buckets[key] = b
	}
	elapsed := now.Sub(b.lastRef).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(rl.burst, b.tokens+elapsed*rl.rate)
		b.lastRef = now
	}
	b.lastSeen = now
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}
	need := (1.0 - b.tokens) / rl.rate
	retrySec := int(math.Ceil(need))
	if retrySec < 1 {
		retrySec = 1
	}
	return false, retrySec
}
