package proxy

import (
	"sync"
	"sync/atomic"

	"github.com/siddharthadhyani/gatehouse/internal/config"
)

// Balancer chooses an upstream for each attempt.
//
// Both strategies skip unhealthy upstreams and honour an exclusion set, which
// is how a retry avoids the instance that just failed: a retry that lands on
// the same dead backend turns one failure into N failed attempts and N
// duplicated log lines.
type Balancer struct {
	mu        sync.Mutex
	strategy  config.Strategy
	upstreams []*Upstream
	current   []int // smooth weighted round-robin accumulator, parallel to upstreams
	turn      uint64
}

// NewBalancer builds a balancer over a fixed initial set.
func NewBalancer(upstreams []*Upstream, strategy config.Strategy) *Balancer {
	b := &Balancer{strategy: strategy}
	b.Replace(upstreams)
	return b
}

// Replace swaps the upstream set, used by configuration reload.
//
// In-flight requests hold their own *Upstream, so replacing the slice never
// invalidates a request that is already forwarding.
func (b *Balancer) Replace(upstreams []*Upstream) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.upstreams = append([]*Upstream(nil), upstreams...)
	b.current = make([]int, len(upstreams))
}

// Upstreams returns a copy of the current set for admin output and health
// wiring.
func (b *Balancer) Upstreams() []*Upstream {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*Upstream(nil), b.upstreams...)
}

// HealthyCount reports how many upstreams are currently eligible.
func (b *Balancer) HealthyCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, u := range b.upstreams {
		if u.Healthy() {
			n++
		}
	}
	return n
}

// Pick returns the next eligible upstream, or nil when none are available.
func (b *Balancer) Pick(exclude map[*Upstream]struct{}) *Upstream {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.strategy {
	case config.StrategyLeastConn:
		return b.pickLeastConnLocked(exclude)
	default:
		return b.pickRoundRobinLocked(exclude)
	}
}

// pickRoundRobinLocked is smooth weighted round-robin (the nginx algorithm):
// each candidate accumulates its weight, the largest is chosen, and the chosen
// one is charged the total weight. The sequence is fair even with weights
// like 5:1:1, where a naive modulo would starve the small backends.
func (b *Balancer) pickRoundRobinLocked(exclude map[*Upstream]struct{}) *Upstream {
	total := 0
	best := -1
	for i, u := range b.upstreams {
		if !u.Healthy() || excluded(exclude, u) {
			continue
		}
		b.current[i] += u.Weight
		total += u.Weight
		if best == -1 || b.current[i] > b.current[best] {
			best = i
		}
	}
	if best == -1 {
		return nil
	}
	b.current[best] -= total
	return b.upstreams[best]
}

// pickLeastConnLocked chooses the healthy upstream with the fewest in-flight
// requests. Ties rotate so a fleet of equally loaded instances still spreads
// traffic evenly.
func (b *Balancer) pickLeastConnLocked(exclude map[*Upstream]struct{}) *Upstream {
	var candidates []int
	for i, u := range b.upstreams {
		if u.Healthy() && !excluded(exclude, u) {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	best := candidates[0]
	for _, i := range candidates[1:] {
		li, lb := b.upstreams[i].Inflight(), b.upstreams[best].Inflight()
		if li < lb {
			best = i
		}
	}
	// Rotate the starting point on ties by counting how many candidates share
	// the minimum load, then advancing one slot per call.
	minLoad := b.upstreams[best].Inflight()
	var tied []int
	for _, i := range candidates {
		if b.upstreams[i].Inflight() == minLoad {
			tied = append(tied, i)
		}
	}
	if len(tied) > 1 {
		idx := int(atomic.AddUint64(&b.turn, 1) % uint64(len(tied)))
		return b.upstreams[tied[idx]]
	}
	return b.upstreams[best]
}

func excluded(set map[*Upstream]struct{}, u *Upstream) bool {
	if len(set) == 0 {
		return false
	}
	_, found := set[u]
	return found
}
