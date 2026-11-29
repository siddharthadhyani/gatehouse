package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/breaker"
	"github.com/siddharthadhyani/gatehouse/internal/config"
	"github.com/siddharthadhyani/gatehouse/internal/health"
	"github.com/siddharthadhyani/gatehouse/internal/metrics"
	"github.com/siddharthadhyani/gatehouse/internal/proxy"
)

// Options are the inputs a Server cannot derive for itself.
type Options struct {
	Config     config.Config
	ConfigPath string
	Logger     *slog.Logger
	Version    string
}

// Server owns both listeners and the live configuration.
//
// Reload replaces the handler behind an indirection rather than mutating a
// running one, so a request in flight always completes against a coherent
// snapshot of the fleet.
type Server struct {
	cfgPath string
	logger  *slog.Logger
	version string
	started time.Time

	mu       sync.RWMutex
	cfg      config.Config
	handler  http.Handler
	resolver *proxy.IPResolver
	balancer *proxy.Balancer
	limiter  *RateLimiter
	targets  []*health.Target

	registry  *metrics.Registry
	metrics   *Metrics
	transport *http.Transport

	public *http.Server
	admin  *http.Server

	healthCancel context.CancelFunc
}

// New builds the runtime and both HTTP servers.
func New(opts Options) (*Server, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	s := &Server{
		cfgPath:  opts.ConfigPath,
		logger:   opts.Logger,
		version:  opts.Version,
		started:  time.Now(),
		registry: metrics.NewRegistry(),
	}
	s.metrics = NewMetrics(s.registry)
	s.transport = &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          1024,
		MaxIdleConnsPerHost:   128,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}

	if err := s.apply(opts.Config); err != nil {
		return nil, err
	}

	cfg := opts.Config
	s.public = &http.Server{
		Addr:              cfg.Listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout(),
		IdleTimeout:       cfg.Server.IdleTimeout(),
		MaxHeaderBytes:    cfg.Server.MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(s.logger.Handler(), slog.LevelWarn),
	}
	s.admin = &http.Server{
		Addr:              cfg.AdminListen,
		Handler:           s.AdminHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.logger.Handler(), slog.LevelWarn),
	}
	return s, nil
}

// apply builds the handler graph for cfg and swaps it in.
func (s *Server) apply(cfg config.Config) error {
	resolver, err := proxy.NewIPResolver(cfg.Server.TrustedProxies)
	if err != nil {
		return fmt.Errorf("trusted proxies: %w", err)
	}

	upstreams, targets, err := s.buildUpstreams(cfg)
	if err != nil {
		return err
	}

	balancer := proxy.NewBalancer(upstreams, cfg.Routing.Strategy)
	prox := proxy.New(proxy.Options{
		Routing:  cfg.Routing,
		Balancer: balancer,
		Resolver: resolver,
		Logger:   s.logger,
		Observer: s.metrics,
	})

	var limiter *RateLimiter
	if cfg.RateLimit.Enabled {
		limiter = NewRateLimiter(cfg.RateLimit, resolver, s.metrics)
	}

	mw := []Middleware{
		Recover(s.logger),
		RequestID,
		AccessLog(s.logger),
		s.metrics.Middleware(),
	}
	if limiter != nil {
		mw = append(mw, limiter.Middleware())
	}
	handler := Chain(prox, mw...)

	s.mu.Lock()
	oldCancel := s.healthCancel
	s.cfg = cfg
	s.resolver = resolver
	s.balancer = balancer
	s.limiter = limiter
	s.targets = targets
	s.handler = handler
	s.healthCancel = nil
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}

	if cfg.Health.Enabled && len(targets) > 0 {
		ctx, cancel := context.WithCancel(context.Background())
		runner := health.NewRunner(targets, cfg.Health.Interval(), cfg.Health.Timeout())
		go runner.Run(ctx)
		if limiter != nil {
			go limiter.Run(ctx)
		}
		s.mu.Lock()
		s.healthCancel = cancel
		s.mu.Unlock()
	} else if limiter != nil {
		ctx, cancel := context.WithCancel(context.Background())
		go limiter.Run(ctx)
		s.mu.Lock()
		s.healthCancel = cancel
		s.mu.Unlock()
	}

	s.logger.Info("configuration applied",
		slog.String("listen", cfg.Listen),
		slog.Int("backends", len(cfg.Backends)),
		slog.String("strategy", string(cfg.Routing.Strategy)),
		slog.Bool("rate_limit", cfg.RateLimit.Enabled))
	return nil
}

// buildUpstreams constructs the fleet, wiring a health target and breaker to
// each backend.
func (s *Server) buildUpstreams(cfg config.Config) ([]*proxy.Upstream, []*health.Target, error) {
	upstreams := make([]*proxy.Upstream, 0, len(cfg.Backends))
	targets := make([]*health.Target, 0, len(cfg.Backends))

	// Health callbacks need the upstream they belong to, which only exists
	// after construction; the index-stable slice lets the callback resolve it.
	for _, b := range cfg.Backends {
		up, err := proxy.NewUpstream(b.Name, b.URL, b.Weight, s.transport)
		if err != nil {
			return nil, nil, err
		}
		if cfg.Breaker.Enabled {
			up.Breaker = breaker.New(breaker.Options{
				FailureThreshold: cfg.Breaker.FailureThreshold,
				OpenFor:          cfg.Breaker.OpenFor(),
				HalfOpenPermits:  cfg.Breaker.HalfOpenPermits,
			})
		}
		if cfg.Health.Enabled {
			target, err := health.NewTarget(b.Name, b.URL, b.HealthPath,
				cfg.Health.Timeout(), cfg.Health.HealthyThreshold, cfg.Health.UnhealthyThreshold,
				func(_ string, healthy bool) { up.SetHealthy(healthy) })
			if err != nil {
				return nil, nil, err
			}
			targets = append(targets, target)
		}
		upstreams = append(upstreams, up)
	}
	return upstreams, targets, nil
}

// Handler is the public entry point. It reads the current handler under a read
// lock so a reload is atomic from the caller's point of view.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		h := s.handler
		s.mu.RUnlock()
		h.ServeHTTP(w, r)
	})
}

// Reload re-reads the configuration file and applies the parts that can change
// without dropping connections.
func (s *Server) Reload() error {
	if s.cfgPath == "" {
		return errors.New("reload: no configuration path recorded")
	}
	next, err := config.Load(s.cfgPath)
	if err != nil {
		return err
	}

	s.mu.RLock()
	current := s.cfg
	s.mu.RUnlock()

	// Rebinding a listener means closing it, which drops connections; that is
	// a restart, and pretending otherwise would be a lie in the logs.
	if next.Listen != current.Listen || next.AdminListen != current.AdminListen {
		return fmt.Errorf("reload: listen/admin_listen changed (%s/%s -> %s/%s); restart required",
			current.Listen, current.AdminListen, next.Listen, next.AdminListen)
	}
	return s.apply(next)
}

// Run serves until ctx is cancelled, then drains within the configured grace
// period.
func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 2)

	go func() {
		if err := s.public.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("public listener: %w", err)
		}
	}()
	go func() {
		if err := s.admin.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("admin listener: %w", err)
		}
	}()

	s.logger.Info("gatehouse listening",
		slog.String("version", s.version),
		slog.String("listen", s.public.Addr),
		slog.String("admin_listen", s.admin.Addr))

	select {
	case <-ctx.Done():
		s.logger.Info("shutdown requested")
	case err := <-errCh:
		_ = s.Close()
		return err
	}

	grace := s.currentConfig().Server.ShutdownGrace()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()

	var wg sync.WaitGroup
	for _, srv := range []*http.Server{s.public, s.admin} {
		wg.Add(1)
		go func(srv *http.Server) {
			defer wg.Done()
			if err := srv.Shutdown(shutdownCtx); err != nil {
				s.logger.Warn("listener did not drain cleanly", slog.String("error", err.Error()))
				_ = srv.Close()
			}
		}(srv)
	}
	wg.Wait()

	_ = s.Close()
	s.logger.Info("shutdown complete")
	return nil
}

// Close stops background work and releases idle upstream connections.
func (s *Server) Close() error {
	s.mu.Lock()
	cancel := s.healthCancel
	s.healthCancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.transport.CloseIdleConnections()
	return nil
}

func (s *Server) currentConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}
