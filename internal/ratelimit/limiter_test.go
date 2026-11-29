package ratelimit

import (
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Unix(1_700_000_000, 0)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestBurstThenSustainedRate(t *testing.T) {
	clk := newClock()
	l := newWithClock(10, 5, 100, clk.Now) // 10 rps, burst 5

	for i := 0; i < 5; i++ {
		if ok, _ := l.Allow("client"); !ok {
			t.Fatalf("request %d inside the burst was rejected", i+1)
		}
	}
	ok, wait := l.Allow("client")
	if ok {
		t.Fatal("request beyond the burst must be rejected")
	}
	// One token at 10 rps is 100ms.
	if wait < 90*time.Millisecond || wait > 110*time.Millisecond {
		t.Fatalf("retry-after = %v, want about 100ms", wait)
	}

	clk.Advance(100 * time.Millisecond)
	if ok, _ := l.Allow("client"); !ok {
		t.Fatal("one token should have refilled after 100ms")
	}
}

func TestKeysAreIndependent(t *testing.T) {
	clk := newClock()
	l := newWithClock(1, 1, 100, clk.Now)

	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("first request for a should pass")
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("second request for a should be limited")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("key b must not be affected by key a")
	}
}

func TestSweepDropsOnlyRefilledBuckets(t *testing.T) {
	clk := newClock()
	l := newWithClock(1, 2, 100, clk.Now)

	l.Allow("idle")
	l.Allow("busy")
	l.Allow("busy")

	clk.Advance(2 * time.Second) // idle has refilled completely, busy has too
	l.Allow("busy")              // busy is active again at t+2s
	l.Sweep()

	if got := l.Size(); got != 1 {
		t.Fatalf("size = %d after sweep, want 1 (only the active key)", got)
	}
}

func TestMemoryIsBoundedByMaxKeys(t *testing.T) {
	clk := newClock()
	l := newWithClock(1, 1, 16, clk.Now)

	for i := 0; i < 500; i++ {
		l.Allow(string(rune('a' + i%26)))
		if i%7 == 0 {
			clk.Advance(time.Second)
		}
	}
	if got := l.Size(); got > 16 {
		t.Fatalf("size = %d, want <= maxKeys 16", got)
	}
}

func TestStatsCountOutcomes(t *testing.T) {
	clk := newClock()
	l := newWithClock(1, 1, 100, clk.Now)

	l.Allow("k") // allowed
	l.Allow("k") // denied
	_, denied, _ := l.Stats()
	if denied != 1 {
		t.Fatalf("denied = %d, want 1", denied)
	}
}

func TestConcurrentAllowIsRaceFree(t *testing.T) {
	clk := newClock()
	l := newWithClock(1e6, 1e6, 1000, clk.Now)

	var wg sync.WaitGroup
	var allowed int64
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				ok, _ := l.Allow("shared")
				if ok {
					mu.Lock()
					allowed++
					mu.Unlock()
				}
			}
		}(i)
	}
	wg.Wait()

	if allowed == 0 {
		t.Fatal("expected some requests to pass")
	}
}

func TestDisabledAllowNConsumesNothing(t *testing.T) {
	l := New(1, 1)
	if ok, _ := l.AllowN("k", 0); !ok {
		t.Fatal("zero-cost request must pass")
	}
	if got := l.Size(); got != 0 {
		t.Fatalf("size = %d, a zero-cost request must not create a bucket", got)
	}
}
