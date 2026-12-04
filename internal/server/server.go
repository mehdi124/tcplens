// Package server runs the agent's HTTP endpoints: metrics, health, readiness and optional pprof.
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"time"
)

// shutdownTimeout bounds how long in-flight requests may take to finish on shutdown. It is a
// variable so tests can shorten it.
var shutdownTimeout = 5 * time.Second

// Config configures the HTTP server.
type Config struct {
	// Addr is the listen address, e.g. ":9890".
	Addr string
	// MetricsPath is where Metrics is served, e.g. "/metrics".
	MetricsPath string
	// Metrics serves the Prometheus metrics.
	Metrics http.Handler
	// Ready reports readiness for /readyz. Nil means always ready.
	Ready func() bool
	// EnablePprof exposes /debug/pprof/.
	EnablePprof bool
}

// Server serves the agent's HTTP endpoints.
type Server struct {
	cfg  Config
	http *http.Server
}

// New builds the server and its routes.
func New(cfg Config) *Server {
	mux := http.NewServeMux()
	mux.Handle("GET "+cfg.MetricsPath, cfg.Metrics)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if cfg.Ready != nil && !cfg.Ready() {
			http.Error(w, "not ready: waiting for first successful collection", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<html><head><title>tcplens</title></head><body><h1>tcplens</h1>`+
			`<ul><li><a href=%q>metrics</a></li><li><a href="/healthz">healthz</a></li>`+
			`<li><a href="/readyz">readyz</a></li></ul></body></html>`, cfg.MetricsPath)
	})
	if cfg.EnablePprof {
		mux.HandleFunc("GET /debug/pprof/", pprof.Index)
		mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	}

	return &Server{
		cfg: cfg,
		http: &http.Server{
			Addr:              cfg.Addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      60 * time.Second, // pprof profiles take up to 30s by default
			IdleTimeout:       90 * time.Second,
		},
	}
}

// Handler returns the router, for tests.
func (s *Server) Handler() http.Handler { return s.http.Handler }

// Run listens on Addr and serves until ctx is canceled, then shuts down gracefully.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.cfg.Addr, err)
	}
	return s.Serve(ctx, ln)
}

// Serve serves on ln until ctx is canceled, then shuts down gracefully.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	errc := make(chan error, 1)
	go func() { errc <- s.http.Serve(ln) }()

	select {
	case err := <-errc:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(shutdownCtx); err != nil {
		// Connections that never send a request (for example a spare connection a client dialed
		// but did not use) keep Shutdown waiting until the deadline. The agent is stopping
		// anyway, so drop whatever is left instead of failing.
		if !errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("shut down http server: %w", err)
		}
		_ = s.http.Close()
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}
