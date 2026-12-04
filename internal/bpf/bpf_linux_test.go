//go:build linux

package bpf

import (
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/mehdi124/tcplens/internal/flow"
)

// requireBPF skips tests that need root and a real kernel unless TCPLENS_BPF_TESTS=1.
// Run them with `make test-bpf` (Linux) or `make docker-test-bpf` (macOS).
func requireBPF(t *testing.T) {
	t.Helper()
	if os.Getenv("TCPLENS_BPF_TESTS") != "1" {
		t.Skip("set TCPLENS_BPF_TESTS=1 to run eBPF tests (needs root)")
	}
	if os.Geteuid() != 0 {
		t.Skip("eBPF tests need root")
	}
}

func TestBPFLoadAndAttach(t *testing.T) {
	requireBPF(t)

	p, err := Load(Options{MaxFlows: 1024})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	info := p.Info()
	if len(info) != 1 || info[0].Hook != "tcp:tcp_retransmit_skb" || info[0].AttachType != "tp_btf" {
		t.Errorf("Info() = %+v", info)
	}
	if _, err := p.Retransmits(); err != nil {
		t.Errorf("Retransmits() on a fresh map: %v", err)
	}
}

func TestBPFCountsRetransmitsUnderPacketLoss(t *testing.T) {
	requireBPF(t)

	p, err := Load(Options{MaxFlows: 1024})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })

	// Drop 30% of packets on loopback so TCP has to retransmit.
	if out, err := exec.Command("tc", "qdisc", "add", "dev", "lo", "root", "netem", "loss", "30%").CombinedOutput(); err != nil {
		t.Skipf("tc netem not available: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tc", "qdisc", "del", "dev", "lo", "root").Run() })

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c); _ = c.Close() }()
		}
	}()
	serverPort := uint16(ln.Addr().(*net.TCPAddr).Port)

	conn := dialWithRetry(t, ln.Addr().String())
	t.Cleanup(func() { _ = conn.Close() })

	payload := make([]byte, 64*1024)
	deadline := time.Now().Add(20 * time.Second)
	_ = conn.SetWriteDeadline(deadline)
	loopback := netip.MustParseAddr("127.0.0.1")

	var counts []flow.Count
	for time.Now().Before(deadline) {
		if _, err := conn.Write(payload); err != nil {
			t.Fatalf("write: %v", err)
		}
		counts, err = p.Retransmits()
		if err != nil {
			t.Fatalf("Retransmits: %v", err)
		}
		for _, c := range counts {
			k := c.Key
			if k.Local == loopback && k.Remote == loopback && (k.LocalPort == serverPort || k.RemotePort == serverPort) && c.Value > 0 {
				t.Logf("counted %d retransmits on %s", c.Value, k)
				return
			}
		}
	}
	for _, c := range counts {
		t.Logf("seen: %s = %d", c.Key, c.Value)
	}
	t.Fatalf("no retransmits counted for the test connection (server port %d) within 20s", serverPort)
}

// dialWithRetry dials addr, retrying because the SYN itself may be dropped by netem.
func dialWithRetry(t *testing.T, addr string) net.Conn {
	t.Helper()
	var lastErr error
	for range 10 {
		c, err := net.DialTimeout("tcp4", addr, 3*time.Second)
		if err == nil {
			return c
		}
		lastErr = err
	}
	t.Fatalf("dial %s: %v", addr, lastErr)
	return nil
}
