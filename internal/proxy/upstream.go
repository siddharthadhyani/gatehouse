// Package proxy implements the forwarding path: upstream selection, header
// hygiene, retries and the circuit breaker handshake around each attempt.
package proxy

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/siddharthadhyani/gatehouse/internal/breaker"
)

// Upstream is one backend instance plus its runtime state.
//
// Mutable state lives behind atomics because the balancer reads it on every
// request while health probes write it from a background goroutine.
type Upstream struct {
	Name      string
	URL       *url.URL
	Weight    int
	Transport transport
	// Breaker is optional; nil means this upstream is never circuit-broken.
	Breaker *breaker.Breaker

	healthy  atomic.Bool
	inflight atomic.Int64
}

// transport is the subset of http.RoundTripper the proxy needs. Narrowing it
// keeps tests able to inject failures without a real network.
type transport interface {
	RoundTrip(req *http.Request) (*http.Response, error)
}

// NewUpstream parses the backend URL and marks it healthy, matching the health
// checker: a fresh process must not fail traffic before the first probe.
func NewUpstream(name, rawURL string, weight int, rt transport) (*Upstream, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse upstream %q: %w", rawURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("upstream %q must use http or https", rawURL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("upstream %q has no host", rawURL)
	}
	if weight <= 0 {
		weight = 1
	}
	up := &Upstream{Name: name, URL: u, Weight: weight, Transport: rt}
	up.healthy.Store(true)
	return up, nil
}

// SetHealthy is called by the health checker when a probe crosses a threshold.
func (u *Upstream) SetHealthy(v bool) { u.healthy.Store(v) }

// Healthy reports the last known state.
func (u *Upstream) Healthy() bool { return u.healthy.Load() }

// Inflight reports the number of requests currently being forwarded.
func (u *Upstream) Inflight() int64 { return u.inflight.Load() }

// acquire marks a request in flight; release must be called exactly once.
func (u *Upstream) acquire() { u.inflight.Add(1) }

func (u *Upstream) release() { u.inflight.Add(-1) }

// String makes log lines and admin output readable.
func (u *Upstream) String() string { return u.Name + " (" + u.URL.String() + ")" }

func (u *Upstream) basePath() string {
	p := strings.TrimSuffix(u.URL.Path, "/")
	return p
}
