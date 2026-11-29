// Package health actively probes upstreams so the balancer can eject a dead
// instance before clients pay for it.
//
// Passive signals (a request failed) always arrive after a client was hurt, so
// they are used only as a second opinion in the proxy. Active probing is what
// keeps a broken upstream out of rotation in the first place.
package health

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultPath is probed when a backend does not specify its own.
const DefaultPath = "/healthz"

// Snapshot is the observable state of one target, safe to serialise to JSON.
type Snapshot struct {
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Healthy     bool      `json:"healthy"`
	LastStatus  int       `json:"last_status"`
	LastError   string    `json:"last_error,omitempty"`
	LastCheck   time.Time `json:"last_check"`
	Successes   int       `json:"consecutive_successes"`
	Failures    int       `json:"consecutive_failures"`
	Transitions int       `json:"transitions"`
}

// Target is one upstream being probed.
type Target struct {
	name      string
	probeURL  string
	client    *http.Client
	healthyAt int // consecutive successes required to re-admit
	sickAt    int // consecutive failures required to eject

	// onChange runs outside the lock whenever the healthy flag flips.
	onChange func(name string, healthy bool)

	mu        sync.Mutex
	healthy   bool
	status    int
	lastErr   string
	checked   time.Time
	okStreak  int
	badStreak int
	flips     int
}

// NewTarget builds a target. The URL is the backend base URL; path defaults to
// DefaultPath.
//
// A target starts healthy: assuming the worst until the first probe completes
// would fail every request in the seconds after boot, which is exactly when a
// fresh instance has no traffic to spare.
func NewTarget(name, baseURL, path string, timeout time.Duration, healthyThreshold, unhealthyThreshold int, onChange func(string, bool)) (*Target, error) {
	if path == "" {
		path = DefaultPath
	}
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("health path %q must start with /", path)
	}
	if healthyThreshold < 1 {
		healthyThreshold = 1
	}
	if unhealthyThreshold < 1 {
		unhealthyThreshold = 1
	}
	probe, err := url.JoinPath(baseURL, path)
	if err != nil {
		return nil, fmt.Errorf("build probe url: %w", err)
	}
	return &Target{
		name:      name,
		probeURL:  probe,
		client:    &http.Client{Timeout: timeout},
		healthyAt: healthyThreshold,
		sickAt:    unhealthyThreshold,
		onChange:  onChange,
		healthy:   true,
	}, nil
}

// Name returns the configured backend name.
func (t *Target) Name() string { return t.name }

// ProbeURL returns the URL that is polled, for diagnostics.
func (t *Target) ProbeURL() string { return t.probeURL }

// Healthy reports the last known state.
func (t *Target) Healthy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.healthy
}

// Check performs one probe and updates the target state.
//
// Probe responses are drained and closed: leaking a probe body every interval
// would exhaust connections on a long-running gateway.
func (t *Target) Check(ctx context.Context) error {
	var probeErr error
	status := 0

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.probeURL, nil)
	if err != nil {
		probeErr = err
	} else {
		req.Header.Set("User-Agent", "gatehouse-health/1")
		resp, err := t.client.Do(req)
		if err != nil {
			probeErr = err
		} else {
			status = resp.StatusCode
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if status < 200 || status > 399 {
				probeErr = fmt.Errorf("probe returned %d", status)
			}
		}
	}

	t.mu.Lock()
	t.checked = time.Now()
	t.status = status
	flipped := false
	if probeErr != nil {
		t.badStreak++
		t.okStreak = 0
		t.lastErr = probeErr.Error()
		if t.healthy && t.badStreak >= t.sickAt {
			t.healthy = false
			flipped = true
		}
	} else {
		t.okStreak++
		t.badStreak = 0
		t.lastErr = ""
		if !t.healthy && t.okStreak >= t.healthyAt {
			t.healthy = true
			flipped = true
		}
	}
	if flipped {
		t.flips++
	}
	healthy := t.healthy
	t.mu.Unlock()

	// Never call back while holding the lock: the callback updates the
	// balancer and may block.
	if flipped && t.onChange != nil {
		t.onChange(t.name, healthy)
	}
	return probeErr
}

// Snapshot copies the current state.
func (t *Target) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Snapshot{
		Name:        t.name,
		URL:         t.probeURL,
		Healthy:     t.healthy,
		LastStatus:  t.status,
		LastError:   t.lastErr,
		LastCheck:   t.checked,
		Successes:   t.okStreak,
		Failures:    t.badStreak,
		Transitions: t.flips,
	}
}

// Runner probes a set of targets on an interval until its context is done.
type Runner struct {
	targets  []*Target
	interval time.Duration
	timeout  time.Duration
}

// NewRunner builds a runner. Probes of different targets run concurrently so
// one hanging backend cannot delay the health verdict of the others.
func NewRunner(targets []*Target, interval, timeout time.Duration) *Runner {
	return &Runner{targets: targets, interval: interval, timeout: timeout}
}

// Run blocks until ctx is cancelled, probing immediately and then every
// interval.
func (r *Runner) Run(ctx context.Context) {
	r.probeAll(ctx)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.probeAll(ctx)
		}
	}
}

func (r *Runner) probeAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, t := range r.targets {
		wg.Add(1)
		go func(t *Target) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, r.timeout)
			defer cancel()
			_ = t.Check(cctx)
		}(t)
	}
	wg.Wait()
}
