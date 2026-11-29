// Package ratelimit implements a token bucket limiter with one bucket per
// client key.
//
// The bucket is the right shape here because it tolerates short bursts while
// still enforcing a sustained rate, which is how real clients behave. A fixed
// window counter would either let a client double its rate across the window
// boundary or reject a legitimate burst.
package ratelimit

import (
	"sync"
	"sync/atomic"
	"time"
)

// DefaultMaxKeys bounds memory. Client keys come from the network (IPs or
// header values), so an unbounded map is a slow memory leak and a DoS vector.
const DefaultMaxKeys = 100_000

// Limiter is safe for concurrent use.
type Limiter struct {
	rate    float64 // tokens per second
	burst   float64 // bucket capacity
	maxKeys int
	now     func() time.Time

	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time

	allowedCount atomic.Uint64
	deniedCount  atomic.Uint64
	evictions    atomic.Uint64
}

type bucket struct {
	tokens float64
	last   time.Time // last refill
	seen   time.Time // last request, used for eviction order
}

// New returns a limiter allowing ratePerSecond sustained and burst at once.
func New(ratePerSecond float64, burst int) *Limiter {
	return newWithClock(ratePerSecond, burst, DefaultMaxKeys, time.Now)
}

func newWithClock(ratePerSecond float64, burst, maxKeys int, now func() time.Time) *Limiter {
	if ratePerSecond <= 0 {
		ratePerSecond = 1
	}
	if burst < 1 {
		burst = 1
	}
	if maxKeys < 1 {
		maxKeys = 1
	}
	return &Limiter{
		rate:      ratePerSecond,
		burst:     float64(burst),
		maxKeys:   maxKeys,
		now:       now,
		buckets:   make(map[string]*bucket, 1024),
		lastSweep: now(),
	}
}

// Allow consumes one token for key and reports whether the request may
// proceed. When the answer is no it also returns how long the client should
// wait before retrying, which is what a Retry-After header needs.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	return l.AllowN(key, 1)
}

// AllowN consumes n tokens.
func (l *Limiter) AllowN(key string, n float64) (bool, time.Duration) {
	if n <= 0 {
		return true, 0
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.maxKeys {
			l.evictLocked(now)
		}
		// A new key starts full: the burst allowance is part of the contract,
		// not a reward for arriving first.
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}

	// Refill before spending. Elapsed time is measured from the last refill,
	// not the last request, so a steady stream cannot starve the refill.
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = min(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}
	b.seen = now

	if b.tokens >= n {
		b.tokens -= n
		l.allowedCount.Add(1)
		return true, 0
	}

	l.deniedCount.Add(1)
	shortfall := n - b.tokens
	wait := time.Duration(shortfall / l.rate * float64(time.Second))
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	return false, wait
}

// Sweep drops buckets that have refilled completely. A full bucket is
// indistinguishable from a bucket that does not exist yet, so dropping it is
// lossless. The server calls this periodically.
func (l *Limiter) Sweep() {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastSweep = now
	for k, b := range l.buckets {
		if now.Sub(b.last).Seconds()*l.rate >= l.burst-b.tokens {
			delete(l.buckets, k)
		}
	}
}

// evictLocked frees room when the cap is reached. It sweeps first, then drops
// the least recently seen bucket. Eviction is deliberately coarse: under
// memory pressure the limiter prefers to forget idle clients rather than grow
// without bound, and a forgotten client simply starts with a full bucket.
func (l *Limiter) evictLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.last).Seconds()*l.rate >= l.burst-b.tokens {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxKeys {
		return
	}
	var oldestKey string
	var oldest time.Time
	for k, b := range l.buckets {
		if oldestKey == "" || b.seen.Before(oldest) {
			oldestKey, oldest = k, b.seen
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
		l.evictions.Add(1)
	}
}

// Size returns the number of tracked buckets.
func (l *Limiter) Size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Stats returns cumulative allow/deny/eviction counts for metrics.
func (l *Limiter) Stats() (allowed, denied, evictions uint64) {
	return l.allowedCount.Load(), l.deniedCount.Load(), l.evictions.Load()
}
