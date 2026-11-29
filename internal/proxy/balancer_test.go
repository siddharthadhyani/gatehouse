package proxy

import (
	"fmt"
	"testing"

	"github.com/siddharthadhyani/gatehouse/internal/config"
)

func balancerUpstreams(t *testing.T, n int) []*Upstream {
	t.Helper()
	ups := make([]*Upstream, n)
	for i := range ups {
		ups[i] = mustUpstream(t, fmt.Sprintf("http://127.0.0.1:%d", 9001+i), 1)
		ups[i].Name = fmt.Sprintf("b%d", i)
	}
	return ups
}

func TestRoundRobinSpreadsEvenly(t *testing.T) {
	ups := balancerUpstreams(t, 3)
	b := NewBalancer(ups, config.StrategyRoundRobin)

	counts := map[string]int{}
	for i := 0; i < 300; i++ {
		u := b.Pick(nil)
		if u == nil {
			t.Fatal("unexpected nil pick")
		}
		counts[u.Name]++
	}
	for name, n := range counts {
		if n != 100 {
			t.Errorf("%s got %d/300 picks, want 100", name, n)
		}
	}
}

func TestRoundRobinHonoursWeights(t *testing.T) {
	heavy := mustUpstream(t, "http://127.0.0.1:9001", 5)
	heavy.Name = "heavy"
	light := mustUpstream(t, "http://127.0.0.1:9002", 1)
	light.Name = "light"

	b := NewBalancer([]*Upstream{heavy, light}, config.StrategyRoundRobin)
	counts := map[string]int{}
	for i := 0; i < 600; i++ {
		counts[b.Pick(nil).Name]++
	}
	if counts["heavy"] != 500 || counts["light"] != 100 {
		t.Fatalf("weights not honoured: %v (want heavy=500 light=100)", counts)
	}
}

func TestBalancerSkipsUnhealthyAndExcluded(t *testing.T) {
	ups := balancerUpstreams(t, 3)
	b := NewBalancer(ups, config.StrategyRoundRobin)

	ups[0].SetHealthy(false)
	excludeB := map[*Upstream]struct{}{ups[1]: {}}

	for i := 0; i < 20; i++ {
		u := b.Pick(excludeB)
		if u == nil {
			t.Fatal("expected c to remain eligible")
		}
		if u != ups[2] {
			t.Fatalf("picked %s, want c", u.Name)
		}
	}

	ups[2].SetHealthy(false)
	// b0 and c are now unhealthy, b is excluded: nothing is eligible.
	if u := b.Pick(excludeB); u != nil {
		t.Fatalf("expected nil with every upstream excluded, got %s", u.Name)
	}
}

func TestLeastConnPrefersIdleUpstream(t *testing.T) {
	ups := balancerUpstreams(t, 3)
	b := NewBalancer(ups, config.StrategyLeastConn)

	// Pretend b0 and b2 are busy.
	ups[0].inflight.Store(9)
	ups[2].inflight.Store(4)

	for i := 0; i < 5; i++ {
		if got := b.Pick(nil); got != ups[1] {
			t.Fatalf("picked %s, want idle b1", got.Name)
		}
	}
}

func TestLeastConnRotatesTies(t *testing.T) {
	ups := balancerUpstreams(t, 2)
	b := NewBalancer(ups, config.StrategyLeastConn)

	counts := map[string]int{}
	for i := 0; i < 100; i++ {
		counts[b.Pick(nil).Name]++
	}
	if counts["b0"] != 50 || counts["b1"] != 50 {
		t.Fatalf("tie rotation is unfair: %v", counts)
	}
}

func TestReplaceSwapsUpstreams(t *testing.T) {
	b := NewBalancer(balancerUpstreams(t, 2), config.StrategyRoundRobin)
	replacement := balancerUpstreams(t, 3)
	b.Replace(replacement)

	if got := len(b.Upstreams()); got != 3 {
		t.Fatalf("upstream count = %d after replace, want 3", got)
	}
	seen := map[string]bool{}
	for i := 0; i < 30; i++ {
		seen[b.Pick(nil).Name] = true
	}
	if len(seen) != 3 {
		t.Fatalf("only %d upstreams received traffic after replace", len(seen))
	}
}

func TestHealthyCount(t *testing.T) {
	ups := balancerUpstreams(t, 3)
	b := NewBalancer(ups, config.StrategyRoundRobin)
	ups[1].SetHealthy(false)
	if got := b.HealthyCount(); got != 2 {
		t.Fatalf("healthy count = %d, want 2", got)
	}
}
