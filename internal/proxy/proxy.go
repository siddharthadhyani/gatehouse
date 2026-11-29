package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/breaker"
	"github.com/siddharthadhyani/gatehouse/internal/config"
	"github.com/siddharthadhyani/gatehouse/internal/logging"
)

// Observer receives one event per attempt. Implementations must be safe for
// concurrent use and must not block; the server wires metrics in here.
type Observer interface {
	Attempt(upstream, method string, status int, err error, d time.Duration)
	Retry(reason string)
}

// Options configures the forwarding handler.
type Options struct {
	Routing  config.Routing
	Balancer *Balancer
	Resolver *IPResolver
	Logger   *slog.Logger
	Observer Observer
}

// Proxy is the http.Handler that forwards requests to an upstream.
type Proxy struct {
	balancer       *Balancer
	policy         retryPolicy
	attemptTimeout time.Duration
	budget         time.Duration
	resolver       *IPResolver
	logger         *slog.Logger
	observer       Observer
	buffers        sync.Pool
}

// New builds a proxy. The balancer owns upstream selection so the admin
// surface and the health checker share one view of the fleet.
func New(opts Options) *Proxy {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Resolver == nil {
		opts.Resolver, _ = NewIPResolver(nil)
	}
	return &Proxy{
		balancer:       opts.Balancer,
		policy:         newRetryPolicy(opts.Routing.MaxRetries, opts.Routing.RetryOnStatus),
		attemptTimeout: opts.Routing.AttemptTimeout(),
		budget:         opts.Routing.BackendTimeout(),
		resolver:       opts.Resolver,
		logger:         opts.Logger,
		observer:       opts.Observer,
		buffers: sync.Pool{New: func() any {
			b := make([]byte, 32<<10)
			return &b
		}},
	}
}

// Balancer exposes the upstream fleet for admin and health wiring.
func (p *Proxy) Balancer() *Balancer { return p.balancer }

// ServeHTTP forwards one request, retrying on another upstream when the retry
// policy allows it.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	clientIP, peerTrusted := p.resolver.ClientIP(r.RemoteAddr, r.Header)

	// One budget for the whole request: retries share it, so a slow upstream
	// cannot multiply the client's worst-case latency by the retry count.
	budgetCtx, cancelBudget := context.WithTimeout(r.Context(), p.budget)
	defer cancelBudget()
	base := r.WithContext(budgetCtx)

	body := snapshotBody(base)
	defer body.close()

	tried := make(map[*Upstream]struct{}, p.policy.maxRetries+1)
	var lastErr error

	for attempt := 0; ; attempt++ {
		up := p.balancer.Pick(tried)
		if up == nil {
			code := "all_upstreams_unavailable"
			if len(tried) > 0 {
				code = "upstream_unreachable"
			}
			p.fail(w, base, http.StatusServiceUnavailable, code,
				"no healthy upstream is available", time.Second, lastErr)
			return
		}
		tried[up] = struct{}{}

		if up.Breaker != nil && !up.Breaker.Allow() {
			p.observe(up.Name, r.Method, 0, breaker.ErrOpen, 0)
			if ok, reason := p.policy.permit(base, attempt, body.replayable); ok {
				p.observeRetry(reason)
				continue
			}
			p.fail(w, base, http.StatusServiceUnavailable, "circuit_open",
				"upstream is temporarily unavailable", time.Second, breaker.ErrOpen)
			return
		}

		attemptCtx, cancelAttempt := context.WithTimeout(budgetCtx, p.attemptTimeout)
		req := outgoingRequest(base, up, clientIP, peerTrusted).WithContext(attemptCtx)
		body.apply(req)

		up.acquire()
		start := time.Now()
		resp, err := up.Transport.RoundTrip(req)
		up.release()
		elapsed := time.Since(start)

		if err != nil {
			cancelAttempt()
			p.observe(up.Name, r.Method, 0, err, elapsed)
			p.markBreaker(up, err)
			lastErr = err
			if replayableError(err) && budgetCtx.Err() == nil {
				if ok, reason := p.policy.permit(base, attempt, body.replayable); ok {
					p.observeRetry(reason)
					continue
				}
			}
			status, code := classifyError(err, budgetCtx)
			p.fail(w, base, status, code, "upstream request failed", 0, err)
			return
		}

		// A retryable status is only retried when the request may be replayed;
		// otherwise the upstream's answer is forwarded as-is.
		if p.policy.statusRetryable(resp.StatusCode) && budgetCtx.Err() == nil {
			if ok, reason := p.policy.permit(base, attempt, body.replayable); ok {
				drainClose(resp.Body)
				cancelAttempt()
				p.observe(up.Name, r.Method, resp.StatusCode, nil, elapsed)
				p.markBreaker(up, fmt.Errorf("upstream status %d", resp.StatusCode))
				p.observeRetry(reason)
				continue
			}
		}

		werr := p.forward(w, resp)
		cancelAttempt()
		p.observe(up.Name, r.Method, resp.StatusCode, werr, elapsed)
		if resp.StatusCode >= 500 {
			p.markBreaker(up, fmt.Errorf("upstream status %d", resp.StatusCode))
		} else {
			p.markBreaker(up, nil)
		}
		if werr != nil && p.logger.Enabled(budgetCtx, slog.LevelWarn) {
			p.logger.WarnContext(budgetCtx, "response copy interrupted",
				slog.String("backend", up.Name),
				slog.String("request_id", logging.RequestID(budgetCtx)),
				slog.String("error", werr.Error()))
		}
		return
	}
}

// forward streams the upstream response to the client.
func (p *Proxy) forward(w http.ResponseWriter, resp *http.Response) error {
	h := w.Header()
	copyHeader(h, resp.Header)
	stripHopByHop(h)
	h.Set("Via", "1.1 gatehouse")

	w.WriteHeader(resp.StatusCode)

	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified ||
		resp.Request != nil && resp.Request.Method == http.MethodHead {
		_ = resp.Body.Close()
		return nil
	}

	bufp := p.buffers.Get().(*[]byte)
	defer p.buffers.Put(bufp)
	_, err := io.CopyBuffer(flushWriter{w}, resp.Body, *bufp)
	_ = resp.Body.Close()
	return err
}

func copyHeader(dst, src http.Header) {
	for k, vv := range src {
		dst[k] = append([]string(nil), vv...)
	}
}

// flushWriter flushes after every write. Server-sent events and streaming
// responses otherwise sit in the bufio buffer until the handler returns, which
// turns a live stream into a batch.
type flushWriter struct{ w http.ResponseWriter }

func (f flushWriter) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	if n > 0 {
		_ = http.NewResponseController(f.w).Flush()
	}
	return n, err
}

// markBreaker records the attempt verdict on the upstream breaker, if any.
func (p *Proxy) markBreaker(up *Upstream, err error) {
	if up.Breaker != nil {
		up.Breaker.Done(err)
	}
}

func (p *Proxy) observe(upstream, method string, status int, err error, d time.Duration) {
	if p.observer != nil {
		p.observer.Attempt(upstream, method, status, err, d)
	}
}

func (p *Proxy) observeRetry(reason string) {
	if p.observer != nil {
		p.observer.Retry(reason)
	}
}

// classifyError maps transport failures to the status the client should see.
func classifyError(err error, budget context.Context) (int, string) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(budget.Err(), context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, "upstream_timeout"
	}
	if errors.Is(err, context.Canceled) {
		// The client hung up. 499 is nginx's convention and keeps this case out
		// of the 5xx error budget, where it does not belong.
		return 499, "client_closed_request"
	}
	return http.StatusBadGateway, "bad_gateway"
}

// fail writes a JSON problem without leaking upstream internals to the client.
func (p *Proxy) fail(w http.ResponseWriter, r *http.Request, status int, code, message string, retryAfter time.Duration, cause error) {
	if cause != nil && p.logger.Enabled(r.Context(), slog.LevelInfo) {
		p.logger.InfoContext(r.Context(), "request failed",
			slog.Int("status", status),
			slog.String("code", code),
			slog.String("path", r.URL.Path),
			slog.String("request_id", logging.RequestID(r.Context())),
			slog.String("cause", cause.Error()))
	}

	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if retryAfter > 0 {
		h.Set("Retry-After", fmt.Sprintf("%d", int(retryAfter.Round(time.Second)/time.Second)))
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":       code,
			"message":    message,
			"request_id": strings.TrimSpace(logging.RequestID(r.Context())),
		},
	})
}

func drainClose(rc io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 64<<10))
	_ = rc.Close()
}
