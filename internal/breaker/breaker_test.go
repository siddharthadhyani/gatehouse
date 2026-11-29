package breaker

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

var errBoom = errors.New("upstream exploded")

func newTestBreaker(clock *fakeClock, threshold int) *Breaker {
	return New(Options{
		FailureThreshold: threshold,
		OpenFor:          10 * time.Second,
		HalfOpenPermits:  1,
		Now:              clock.Now,
	})
}

func failN(t *testing.T, b *Breaker, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if !b.Allow() {
			t.Fatalf("Allow rejected on failure %d/%d while closed", i+1, n)
		}
		b.Done(errBoom)
	}
}

func TestOpensAfterConsecutiveFailures(t *testing.T) {
	clock := newClock()
	b := newTestBreaker(clock, 3)

	failN(t, b, 2)
	if got := b.State(); got != Closed {
		t.Fatalf("state after 2 failures = %v, want closed", got)
	}
	failN(t, b, 1)
	if got := b.State(); got != Open {
		t.Fatalf("state after 3 failures = %v, want open", got)
	}
	if b.Allow() {
		t.Fatal("open circuit must reject")
	}
}

func TestSuccessResetsFailureStreak(t *testing.T) {
	clock := newClock()
	b := newTestBreaker(clock, 3)

	failN(t, b, 2)
	if !b.Allow() {
		t.Fatal("expected permit while closed")
	}
	b.Done(nil)
	failN(t, b, 2)

	if got := b.State(); got != Closed {
		t.Fatalf("state = %v; two failures either side of a success must not open the circuit", got)
	}
}

func TestHalfOpenAllowsLimitedTrials(t *testing.T) {
	clock := newClock()
	b := newTestBreaker(clock, 1)
	failN(t, b, 1)

	// Still cooling down.
	if b.Allow() {
		t.Fatal("circuit must stay shut during the cooldown")
	}

	clock.Advance(10 * time.Second)
	if !b.Allow() {
		t.Fatal("expected the first trial after the cooldown")
	}
	// HalfOpenPermits is 1 and the trial is still in flight.
	if b.Allow() {
		t.Fatal("second concurrent trial must be rejected while the first is in flight")
	}

	b.Done(nil)
	if got := b.State(); got != Closed {
		t.Fatalf("state = %v after a successful trial, want closed", got)
	}
}

func TestFailedTrialRestartsCooldown(t *testing.T) {
	clock := newClock()
	b := newTestBreaker(clock, 1)
	failN(t, b, 1)

	clock.Advance(10 * time.Second)
	if !b.Allow() {
		t.Fatal("expected a trial")
	}
	b.Done(errBoom)

	if got := b.State(); got != Open {
		t.Fatalf("state = %v after a failed trial, want open", got)
	}
	// A flapping upstream must be probed once per interval, not continuously.
	if b.Allow() {
		t.Fatal("circuit reopened without a fresh cooldown")
	}
	clock.Advance(10 * time.Second)
	if !b.Allow() {
		t.Fatal("expected a new trial after the restarted cooldown")
	}
}

func TestStateObservesCooldownEvenWithoutTraffic(t *testing.T) {
	clock := newClock()
	b := newTestBreaker(clock, 1)
	failN(t, b, 1)

	clock.Advance(9 * time.Second)
	if got := b.State(); got != Open {
		t.Fatalf("state = %v at t+9s, want open", got)
	}
	clock.Advance(time.Second)
	if got := b.State(); got != HalfOpen {
		t.Fatalf("state = %v at t+10s, want half_open", got)
	}
}

func TestConcurrentUseIsRaceFree(t *testing.T) {
	clock := newClock()
	b := newTestBreaker(clock, 2)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if b.Allow() {
					if (i+j)%2 == 0 {
						b.Done(errBoom)
					} else {
						b.Done(nil)
					}
				}
				_ = b.State()
				_ = b.Transitions()
			}
		}(i)
	}
	wg.Wait()

	// No assertion on the final state: with a mix of outcomes it is a race by
	// design. What matters is that -race reports nothing and the counters stay
	// consistent.
	if b.Transitions() == 0 {
		t.Fatal("expected at least one state transition")
	}
}
