package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestServer(ready *atomic.Bool, pprof bool) *Server {
	return New(Config{
		Addr:        "127.0.0.1:0",
		MetricsPath: "/metrics",
		Metrics: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("tcplens_up 1\n"))
		}),
		Ready:       ready.Load,
		EnablePprof: pprof,
	})
}

func get(t *testing.T, h http.Handler, method, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Code, rec.Body.String()
}

func TestRoutes(t *testing.T) {
	var ready atomic.Bool
	h := newTestServer(&ready, false).Handler()

	tests := []struct {
		name     string
		method   string
		path     string
		wantCode int
		wantBody string
	}{
		{"metrics", http.MethodGet, "/metrics", http.StatusOK, "tcplens_up 1"},
		{"healthz", http.MethodGet, "/healthz", http.StatusOK, "ok"},
		{"readyz before first collection", http.MethodGet, "/readyz", http.StatusServiceUnavailable, "not ready"},
		{"index", http.MethodGet, "/", http.StatusOK, `href="/metrics"`},
		{"unknown path", http.MethodGet, "/nope", http.StatusNotFound, ""},
		{"wrong method", http.MethodPost, "/metrics", http.StatusMethodNotAllowed, ""},
		{"pprof disabled", http.MethodGet, "/debug/pprof/", http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := get(t, h, tt.method, tt.path)
			if code != tt.wantCode {
				t.Errorf("status = %d, want %d", code, tt.wantCode)
			}
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body = %q, want it to contain %q", body, tt.wantBody)
			}
		})
	}

	ready.Store(true)
	if code, _ := get(t, h, http.MethodGet, "/readyz"); code != http.StatusOK {
		t.Errorf("readyz after ready: status = %d, want 200", code)
	}
}

func TestNilReadyMeansReady(t *testing.T) {
	s := New(Config{Addr: ":0", MetricsPath: "/metrics", Metrics: http.NotFoundHandler()})
	if code, _ := get(t, s.Handler(), http.MethodGet, "/readyz"); code != http.StatusOK {
		t.Errorf("status = %d, want 200", code)
	}
}

func TestPprofEnabled(t *testing.T) {
	var ready atomic.Bool
	code, body := get(t, newTestServer(&ready, true).Handler(), http.MethodGet, "/debug/pprof/")
	if code != http.StatusOK || !strings.Contains(body, "goroutine") {
		t.Errorf("pprof index: status %d, body %.80q", code, body)
	}
}

func TestServeAndShutdown(t *testing.T) {
	var ready atomic.Bool
	s := newTestServer(&ready, false)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()

	resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "ok" {
		t.Errorf("healthz over TCP: %d %q", resp.StatusCode, body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve returned %v, want nil after graceful shutdown", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
}

func TestRunListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	s := New(Config{Addr: ln.Addr().String(), MetricsPath: "/metrics", Metrics: http.NotFoundHandler()})
	err = s.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "listen on") {
		t.Fatalf("Run on a used port: error = %v, want listen error", err)
	}
}

func TestShutdownDropsIdleNewConnections(t *testing.T) {
	old := shutdownTimeout
	shutdownTimeout = 200 * time.Millisecond
	t.Cleanup(func() { shutdownTimeout = old })

	var ready atomic.Bool
	s := newTestServer(&ready, false)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()

	// A connection that never sends a request keeps http.Server.Shutdown waiting.
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}
