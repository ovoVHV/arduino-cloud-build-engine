package api

import (
	"fmt"
	"testing"
	"time"
)

func TestRateLimiterBoundsKeyState(t *testing.T) {
	rl := newRateLimiter(60, 1)
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	rl.nowFunc = func() time.Time { return now }

	for i := 0; i < rateLimiterMaxBuckets; i++ {
		if allowed, _ := rl.Allow(fmt.Sprintf("owner-%d", i)); !allowed {
			t.Fatalf("key %d rejected before capacity", i)
		}
	}
	if len(rl.buckets) != rateLimiterMaxBuckets {
		t.Fatalf("bucket count=%d, want %d", len(rl.buckets), rateLimiterMaxBuckets)
	}
	if allowed, retry := rl.Allow("overflow"); allowed || retry != rateLimiterFullRetry {
		t.Fatalf("overflow key: allowed=%v retry=%d", allowed, retry)
	}
	if len(rl.buckets) != rateLimiterMaxBuckets {
		t.Fatalf("bucket count grew past cap: %d", len(rl.buckets))
	}
	now = now.Add(time.Second)
	if allowed, _ := rl.Allow(fmt.Sprintf("owner-%d", rateLimiterMaxBuckets-1)); !allowed {
		t.Fatal("existing key did not replenish while full")
	}

	now = now.Add(rateLimiterIdleTTL + time.Second)
	if allowed, _ := rl.Allow("after-expiry"); !allowed {
		t.Fatal("new key rejected after stale buckets expired")
	}
	if len(rl.buckets) != 1 {
		t.Fatalf("stale buckets were not reclaimed: got %d entries", len(rl.buckets))
	}
}

func TestRateLimiterRejectsOversizedKeysWithoutStoring(t *testing.T) {
	rl := newRateLimiter(60, 1)
	if allowed, retry := rl.Allow(string(make([]byte, 129))); allowed || retry != rateLimiterFullRetry {
		t.Fatalf("oversized key: allowed=%v retry=%d", allowed, retry)
	}
	if len(rl.buckets) != 0 {
		t.Fatalf("oversized key allocated bucket state: %d", len(rl.buckets))
	}
}
