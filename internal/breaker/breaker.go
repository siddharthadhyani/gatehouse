// Package breaker implements the circuit-breaker state machine used to stop
// hammering an upstream that is already failing.
//
// The important property is not "reject after N errors". It is that a failing
// upstream stops receiving traffic *and* that recovery is probed with a small,
// bounded amount of real traffic. Without the second half, an upstream that
// recovers during an outage gets a full thundering herd one timeout later.
package breaker

import (
	"errors"
	"sync"
	"time"
)

// ErrOpen is returned by Allow while the circuit is open.
var ErrOpen = errors.New("circuit breaker open")

// State is the observable circuit state, exported for metrics.
type State int

const (
	// Closed means traffic flows normally.
	Closed State = iota
	// Open means every request is rejected without contacting the upstream.
	Open
	// HalfOpen means a bounded number of trial requests are allowed through.
	HalfOpen
)

func (s State) String() string {
	switch s {
	case Open:
		return "open"
	case HalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}

// Options configures a Breaker. Zero values are replaced with sane defaults by
// New, but production values come from the gateway config.
type Options struct {
	// FailureThreshold is the number of consecutive failures that opens the
	// circuit.
	FailureThreshold int
	// OpenFor is how long the circuit stays open before probing.
	OpenFor time.Duration
	// HalfOpenPermits is how many concurrent trials are allowed while probing.
	HalfOpenPermits int
	// Now is injectable so tests do not sleep. Defaults to time.Now.
	Now func() time.Time
}

// Breaker is safe for concurrent use.
type Breaker struct {
	opts Options

	mu        sync.Mutex
	state     State
	failures  int
	openedAt  time.Time
	trials    int // in-flight half-open permits
	changes   uint64
	lastState State
}

// New builds a closed breaker.
func New(opts Options) *Breaker {
	if opts.FailureThreshold < 1 {
		opts.FailureThreshold = 5
	}
	if opts.OpenFor <= 0 {
		opts.OpenFor = 5 * time.Second
	}
	if opts.HalfOpenPermits < 1 {
		opts.HalfOpenPermits = 1
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Breaker{opts: opts, state: Closed, lastState: Closed}
}

// Allow reports whether a request may be attempted. When it returns false the
// caller should fail fast (503) rather than queue.
//
// Every successful Allow must be paired with exactly one Done.
func (b *Breaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case Open:
		// Still cooling down: reject.
		if b.opts.Now().Sub(b.openedAt) < b.opts.OpenFor {
			return false
		}
		// Cooldown elapsed: move to half-open and hand out the first permit.
		b.state = HalfOpen
		b.trials = 0
		b.changes++

	case HalfOpen:
		if b.trials >= b.opts.HalfOpenPermits {
			return false
		}
	}

	b.trials++
	b.lastState = b.state
	return true
}

// Done records the outcome of a permitted request. Any non-nil error counts as
// a failure.
func (b *Breaker) Done(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.trials > 0 {
		b.trials--
	}

	if err == nil {
		// A single confirmed success is enough to trust a recovered upstream
		// again. Requiring more would keep the breaker shut while the upstream
		// is demonstrably healthy.
		b.failures = 0
		if b.state == HalfOpen {
			b.state = Closed
			b.changes++
			b.lastState = Closed
		}
		return
	}

	if b.state == HalfOpen {
		// The trial failed: back to open with a fresh cooldown, so a flapping
		// upstream is probed once per OpenFor rather than continuously.
		b.state = Open
		b.openedAt = b.opts.Now()
		b.changes++
		b.lastState = Open
		return
	}

	b.failures++
	if b.failures >= b.opts.FailureThreshold {
		b.state = Open
		b.openedAt = b.opts.Now()
		b.changes++
		b.lastState = Open
	}
}

// State returns the current state. Calling it may complete an open cooldown to
// half-open, which is what makes the transition observable in metrics even
// when no traffic arrives.
func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == Open && b.opts.Now().Sub(b.openedAt) >= b.opts.OpenFor {
		b.state = HalfOpen
		b.trials = 0
		b.changes++
		b.lastState = HalfOpen
	}
	return b.state
}

// Transitions returns how many times the state changed, for metrics.
func (b *Breaker) Transitions() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.changes
}

// Reset forces the breaker closed. Used by the admin surface and by tests.
func (b *Breaker) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state = Closed
	b.failures = 0
	b.trials = 0
	b.openedAt = time.Time{}
	b.changes++
	b.lastState = Closed
}
