package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/mehdi124/tcplens/internal/bpf"
	"github.com/mehdi124/tcplens/internal/flow"
)

// syncBuffer is a bytes.Buffer safe for one writer goroutine and one reader.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fakePrograms stands in for loaded eBPF programs.
type fakePrograms struct {
	counts []flow.Count
	closed atomic.Bool
	opts   bpf.Options
}

func (f *fakePrograms) Retransmits() ([]flow.Count, error)        { return f.counts, nil }
func (f *fakePrograms) Connections() ([]flow.Count, error)        { return nil, nil }
func (f *fakePrograms) ConnectLatency() ([]flow.HistCount, error) { return nil, nil }
func (f *fakePrograms) RTT() ([]flow.HistCount, error)            { return nil, nil }
func (f *fakePrograms) Resets() ([]flow.Count, error)             { return nil, nil }
func (f *fakePrograms) Drops() ([]flow.Count, error)              { return nil, nil }
func (f *fakePrograms) DNS() ([]flow.HistCount, error)            { return nil, nil }
func (f *fakePrograms) DNSTimeouts() ([]flow.Count, error)        { return nil, nil }
func (f *fakePrograms) Failures() []bpf.FeatureError {
	return []bpf.FeatureError{{Feature: "rtt", Err: errors.New("no BTF for tcp_probe")}}
}
func (f *fakePrograms) Close() error { f.closed.Store(true); return nil }
func (f *fakePrograms) Info() []bpf.ProgramInfo {
	return []bpf.ProgramInfo{{Program: "retransmit", Hook: "tcp:tcp_retransmit_skb", AttachType: "tp_btf"}}
}

func (f *fakePrograms) load(opts bpf.Options) (programs, error) {
	f.opts = opts
	return f, nil
}

func noEnv(string) string { return "" }

var defaultKubeClient = newKubeClient

func failLoader(bpf.Options) (programs, error) { return nil, bpf.ErrNoBTF }

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestRunVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"--version"}, noEnv, &out, &errOut, failLoader); err != nil {
		t.Fatalf("run --version: %v", err)
	}
	if !strings.HasPrefix(out.String(), "tcplens ") {
		t.Errorf("version output = %q, want prefix %q", out.String(), "tcplens ")
	}
}

func TestRunErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
		wantIs  error
	}{
		{name: "invalid log level", args: []string{"--log-level", "loud"}, wantErr: "invalid log level"},
		{name: "unknown flag", args: []string{"--nope"}, wantErr: "flag provided but not defined"},
		{name: "help", args: []string{"--help"}, wantIs: flag.ErrHelp},
		{name: "load failure", args: []string{"--ephemeral-range-path", "/nonexistent"}, wantIs: bpf.ErrNoBTF},
		{name: "no cluster", args: []string{"--kubernetes", "true", "--kubeconfig", "/nonexistent", "--ephemeral-range-path", "/nonexistent"}, wantErr: "use --kubernetes=false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			fake := &fakePrograms{}
			load := failLoader
			if tt.wantIs == nil {
				load = fake.load
			}
			err := run(context.Background(), tt.args, noEnv, &out, &errOut, load)
			if err == nil {
				t.Fatal("expected an error")
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("error = %v, want %v", err, tt.wantIs)
			}
			if tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestRunServesMetricsAndStopsOnCancel(t *testing.T) {
	addr := freeAddr(t)
	fake := &fakePrograms{counts: []flow.Count{{
		Key: flow.Key{
			Local: netip.MustParseAddr("10.0.0.1"), Remote: netip.MustParseAddr("10.0.0.2"),
			LocalPort: 40000, RemotePort: 443, Tag: uint8(flow.StateEstablished),
		},
		Value: 7,
	}}}

	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	var errOut syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"--listen-address", addr, "--max-flows", "4096", "--ephemeral-range-path", "/nonexistent"},
			noEnv, &out, &errOut, fake.load)
	}()

	body := waitForReady(t, "http://"+addr)
	for _, want := range []string{
		`tcplens_tcp_retransmits_total{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",role="client",state="ESTABLISHED"} 7`,
		`tcplens_agent_bpf_program_info{attach_type="tp_btf",hook="tcp:tcp_retransmit_skb",program="retransmit"} 1`,
		"tcplens_agent_build_info{",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after context cancel")
	}
	if !fake.closed.Load() {
		t.Error("programs were not closed on shutdown")
	}
	if fake.opts.MaxFlows != 4096 || fake.opts.RTTSampleRate != 8 {
		t.Errorf("options passed to loader = %+v, want MaxFlows 4096 and RTTSampleRate 8", fake.opts)
	}
	logs := errOut.String()
	for _, want := range []string{"starting tcplens-agent", "attached eBPF program", "eBPF feature disabled", "shutting down"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs missing %q: %s", want, logs)
		}
	}
}

// TestRunPushesOTLP runs the agent with an OTLP/HTTP endpoint and checks that its metrics arrive,
// including the final push on shutdown.
func TestRunPushesOTLP(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
	}))
	defer collector.Close()

	addr := freeAddr(t)
	fake := &fakePrograms{}
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	var errOut syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"--listen-address", addr, "--ephemeral-range-path", "/nonexistent",
			"--otlp-endpoint", collector.URL, "--otlp-interval", "1h"},
			func(k string) string { return map[string]string{"NODE_NAME": "node-a"}[k] }, &out, &errOut, fake.load)
	}()
	waitForReady(t, "http://"+addr)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) == 0 {
		t.Fatalf("nothing pushed over OTLP; logs: %s", errOut.String())
	}
	// The protobuf request carries metric names and attribute values as plain strings.
	all := string(bytes.Join(bodies, nil))
	for _, want := range []string{"tcplens_agent_build_info", "tcplens-agent", "node-a"} {
		if !strings.Contains(all, want) {
			t.Errorf("OTLP export missing %q", want)
		}
	}
	if !strings.Contains(errOut.String(), "pushing metrics over OTLP") {
		t.Errorf("logs missing the OTLP start line: %s", errOut.String())
	}
}

func TestRunRejectsBadOTLPEndpoint(t *testing.T) {
	fake := &fakePrograms{}
	err := run(context.Background(), []string{"--listen-address", freeAddr(t), "--ephemeral-range-path", "/nonexistent",
		"--otlp-endpoint", "ftp://collector"}, noEnv, io.Discard, io.Discard, fake.load)
	if err == nil || !strings.Contains(err.Error(), "invalid OTLP endpoint") {
		t.Errorf("error = %v, want invalid OTLP endpoint", err)
	}
}

func TestRunReturnsServerError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	fake := &fakePrograms{}
	var out bytes.Buffer
	var errOut syncBuffer
	err = run(context.Background(), []string{"--listen-address", ln.Addr().String(), "--ephemeral-range-path", "/nonexistent"},
		noEnv, &out, &errOut, fake.load)
	if err == nil || !strings.Contains(err.Error(), "listen on") {
		t.Fatalf("error = %v, want listen error", err)
	}
	if !fake.closed.Load() {
		t.Error("programs were not closed after a server failure")
	}
}

// waitForReady polls /readyz until the first collection succeeded, then returns /metrics.
func waitForReady(t *testing.T, base string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(base + "/readyz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				resp, err := http.Get(base + "/metrics")
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				b, _ := io.ReadAll(resp.Body)
				return string(b)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("agent did not become ready")
	return ""
}

func TestRunKubernetesLabels(t *testing.T) {
	yes := true
	client := fake.NewClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-abc12-x", Namespace: "shop", UID: "uid-web",
				Labels:          map[string]string{"pod-template-hash": "abc12"},
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-abc12", Controller: &yes}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIPs: []corev1.PodIP{{IP: "10.0.0.1"}}},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "shop"},
			Spec:       corev1.ServiceSpec{ClusterIPs: []string{"10.0.0.2"}},
		},
	)
	newKubeClient = func(string, string) (kubernetes.Interface, error) { return client, nil }
	t.Cleanup(func() { newKubeClient = defaultKubeClient })

	addr := freeAddr(t)
	fake := &fakePrograms{counts: []flow.Count{{
		Key: flow.Key{
			Local: netip.MustParseAddr("10.0.0.1"), Remote: netip.MustParseAddr("10.0.0.2"),
			LocalPort: 40000, RemotePort: 443, Tag: uint8(flow.StateEstablished),
		},
		Value: 7,
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	var errOut syncBuffer
	done := make(chan error, 1)
	env := map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}
	go func() {
		done <- run(ctx, []string{"--listen-address", addr, "--ephemeral-range-path", "/nonexistent", "--cgroup-root", "/nonexistent"},
			func(k string) string { return env[k] }, &out, &errOut, fake.load)
	}()

	body := waitForReady(t, "http://"+addr)
	want := `tcplens_tcp_retransmits_total{local_namespace="shop",local_pod="web-abc12-x",local_workload="web",port="443",remote_kind="service",remote_namespace="shop",remote_workload="api",role="client",state="ESTABLISHED"} 7`
	if !strings.Contains(body, want) {
		t.Errorf("/metrics missing %q:\n%s", want, body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"mode":"kubernetes"`, "Kubernetes metadata synced", "host network cannot be identified"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("logs missing %q", want)
		}
	}
}
