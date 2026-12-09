package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mehdi124/tcplens/internal/bpf"
	"github.com/mehdi124/tcplens/internal/xdprules"
)

type fakeXDP struct {
	mu     sync.Mutex
	opts   bpf.XDPOptions
	rules  []xdprules.Rule
	sets   int
	closed bool
}

func (f *fakeXDP) SetRules(r []xdprules.Rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules, f.sets = r, f.sets+1
	return nil
}

func (f *fakeXDP) Rules() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rules)
}

func (f *fakeXDP) Counts() ([]bpf.XDPCount, error) {
	return []bpf.XDPCount{{Interface: "eth0", Verdict: bpf.XDPBlocked, Packets: 4}}, nil
}

func (f *fakeXDP) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func useFakeXDP(t *testing.T) *fakeXDP {
	t.Helper()
	fake := &fakeXDP{}
	oldLoad, oldInterval := loadXDP, xdpReloadInterval
	loadXDP = func(o bpf.XDPOptions) (xdpFilter, error) { fake.opts = o; return fake, nil }
	xdpReloadInterval = 20 * time.Millisecond
	t.Cleanup(func() { loadXDP, xdpReloadInterval = oldLoad, oldInterval })
	return fake
}

func TestRunXDP(t *testing.T) {
	fake := useFakeXDP(t)
	rules := filepath.Join(t.TempDir(), "rules")
	if err := os.WriteFile(rules, []byte("block 203.0.113.0/24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	var errOut syncBuffer
	done := make(chan error, 1)
	programs := &fakePrograms{}
	go func() {
		done <- run(ctx, []string{"--listen-address", addr, "--ephemeral-range-path", "/nonexistent",
			"--xdp-interfaces", "eth0", "--xdp-rules", rules, "--xdp-rate-limit", "500", "--xdp-dry-run"},
			noEnv, &bytes0{}, &errOut, programs.load)
	}()

	body := waitForReady(t, "http://"+addr)
	for _, want := range []string{
		`tcplens_xdp_packets_total{interface="eth0",verdict="blocked"} 4`,
		"tcplens_xdp_rules 1",
		"tcplens_xdp_dry_run 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
	if o := fake.opts; len(o.Interfaces) != 1 || o.RateLimit != 500 || !o.DryRun {
		t.Errorf("XDP options = %+v", o)
	}

	// A broken file keeps the rules, a valid change replaces them.
	if err := os.WriteFile(rules, []byte("drop everything\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(errOut.String(), "invalid XDP rules") })
	if fake.Rules() != 1 {
		t.Errorf("rules after an invalid file = %d, want 1", fake.Rules())
	}
	if err := os.WriteFile(rules, []byte("block 203.0.113.0/24\nallow 10.0.0.0/8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return fake.Rules() == 2 })

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !fake.closed {
		t.Error("XDP filter not detached on shutdown")
	}
}

func TestRunXDPErrors(t *testing.T) {
	useFakeXDP(t)
	bad := filepath.Join(t.TempDir(), "rules")
	if err := os.WriteFile(bad, []byte("block nonsense\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--xdp-interfaces", "eth0", "--xdp-rules", bad},
		{"--xdp-interfaces", "eth0", "--xdp-rules", bad + ".missing"},
	} {
		err := run(context.Background(), append([]string{"--listen-address", freeAddr(t), "--ephemeral-range-path", "/nonexistent"}, args...),
			noEnv, &bytes0{}, &syncBuffer{}, (&fakePrograms{}).load)
		if err == nil || !strings.Contains(err.Error(), "XDP rules") {
			t.Errorf("run(%v) = %v", args, err)
		}
	}
	loadXDP = func(bpf.XDPOptions) (xdpFilter, error) { return nil, errors.New("no such interface") }
	err := run(context.Background(), []string{"--listen-address", freeAddr(t), "--ephemeral-range-path", "/nonexistent",
		"--xdp-interfaces", "eth9", "--xdp-rate-limit", "10"}, noEnv, &bytes0{}, &syncBuffer{}, (&fakePrograms{}).load)
	if err == nil || !strings.Contains(err.Error(), "attach XDP filter") {
		t.Errorf("attach failure: %v", err)
	}
}

// waitFor polls cond for up to 5 seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// bytes0 discards writes.
type bytes0 struct{}

func (bytes0) Write(p []byte) (int, error) { return len(p), nil }
