//go:build linux

package bpf

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/btf"
	"github.com/cilium/ebpf/features"
	"golang.org/x/sys/unix"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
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

// family is an address family the functional tests run over loopback.
type family struct {
	name    string
	network string
	listen  string
	ip      netip.Addr
}

var families = []family{
	{name: "ipv4", network: "tcp4", listen: "127.0.0.1:0", ip: netip.MustParseAddr("127.0.0.1")},
	{name: "ipv6", network: "tcp6", listen: "[::1]:0", ip: netip.MustParseAddr("::1")},
}

// forEachModeAndFamily runs fn for every attach mode and address family.
func forEachModeAndFamily(t *testing.T, fn func(*testing.T, *Programs, family)) {
	t.Helper()
	requireBPF(t)
	for _, mode := range attachModes {
		for _, fam := range families {
			t.Run(string(mode)+"/"+fam.name, func(t *testing.T) {
				requireFamily(t, fam)
				fn(t, load(t, mode), fam)
			})
		}
	}
}

// requireFamily skips the test if loopback has no address of the family (IPv6 can be disabled
// in containers).
func requireFamily(t *testing.T, fam family) {
	t.Helper()
	ln, err := net.Listen(fam.network, fam.listen)
	if err != nil {
		t.Skipf("%s loopback not available: %v", fam.name, err)
	}
	_ = ln.Close()
}

// attachRawTPWithBTFFile is a test-only mode: raw_tp hooks relocated against a BTF file and
// using bpf_probe_read, as on a kernel without built-in BTF before Linux 5.5.
const attachRawTPWithBTFFile AttachMode = "raw_tp+btf_file"

// attachModes are the hook types every functional test runs with.
var attachModes = []AttachMode{AttachTPBTF, AttachFentry, AttachRawTP, attachRawTPWithBTFFile}

// btfDir copies the kernel's own BTF into a directory as <release>.btf, as BTFHub would
// provide it.
func btfDir(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(builtinBTFPath)
	if err != nil {
		t.Skipf("no kernel BTF to copy: %v", err)
	}
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, unix.ByteSliceToString(uts.Release[:])+".btf"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// load loads every feature with the given hook type and fails the test on any feature error.
func load(t *testing.T, mode AttachMode) *Programs {
	t.Helper()
	if (mode == AttachTPBTF || mode == AttachFentry) && !kernelHasTracing() {
		t.Skipf("%s needs Linux 5.5", mode)
	}
	opts := Options{MaxFlows: 1024, RTTSampleRate: 1, AttachMode: mode, DNS: true}
	if mode == attachRawTPWithBTFFile {
		opts.AttachMode, opts.KernelBTF = AttachRawTP, btfDir(t)
		forceLegacyProbeRead = true
	}
	p, err := Load(opts)
	forceLegacyProbeRead = false
	mode = opts.AttachMode
	if mode == AttachFentry && errors.Is(err, ebpf.ErrNotSupported) {
		// Some kernels (for example arm64 before 6.0, or builds without ftrace direct calls)
		// have no BPF trampolines. Load reports it; the fallback cannot be exercised here.
		t.Skipf("fentry is not supported by this kernel: %v", err)
	}
	if err != nil {
		t.Fatalf("Load(%s): %v", mode, err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if f := unexpectedFailures(p, mode); len(f) > 0 {
		t.Fatalf("Load(%s) failures: %v", mode, f)
	}
	for _, i := range p.Info() {
		if i.AttachType != string(mode) {
			t.Errorf("%s attached as %s in mode %s", i.Program, i.AttachType, mode)
		}
	}
	return p
}

// kernelHasTracing reports whether the kernel runs tp_btf and fentry programs (Linux 5.5+).
// Older kernels attach raw_tp programs.
var kernelHasTracing = sync.OnceValue(func() bool {
	return features.HaveProgramType(ebpf.Tracing) == nil
})

// kernelHasDropReasons reports whether the kernel passes a drop reason to skb:kfree_skb
// (Linux 5.17+), which the drops feature needs.
var kernelHasDropReasons = sync.OnceValue(func() bool {
	spec, err := btf.LoadKernelSpec()
	if err != nil {
		return false
	}
	var e *btf.Enum
	return spec.TypeByName("skb_drop_reason", &e) == nil
})

// unexpectedFailures returns the load failures a kernel and attach mode should not have. The
// drops feature has only a tp_btf hook and needs Linux 5.17; DNS has no fentry hook.
func unexpectedFailures(p *Programs, mode AttachMode) []FeatureError {
	var out []FeatureError
	for _, f := range p.Failures() {
		if f.Feature == FeatureDrops && (mode == AttachFentry || mode == AttachRawTP || !kernelHasDropReasons()) {
			continue
		}
		if f.Feature == FeatureDNS && mode == AttachFentry {
			continue
		}
		out = append(out, f)
	}
	return out
}

func TestBPFFentryFallbackAttachesEveryFeature(t *testing.T) {
	requireBPF(t)
	p := load(t, AttachFentry)
	if len(p.Info()) != 5 {
		t.Errorf("Info() = %+v, want 5 fentry programs", p.Info())
	}
}

func TestBPFRawTPWithBTFFileAttachesEveryFeature(t *testing.T) {
	requireBPF(t)
	p := load(t, attachRawTPWithBTFFile)
	if len(p.Info()) != 7 {
		t.Errorf("Info() = %+v, want 7 raw_tp programs", p.Info())
	}
}

func TestBPFKernelBTFErrors(t *testing.T) {
	requireBPF(t)
	if _, err := Load(Options{KernelBTF: t.TempDir()}); err == nil || !strings.Contains(err.Error(), ".btf in") {
		t.Errorf("empty BTF directory: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.btf")
	if err := os.WriteFile(bad, []byte("not btf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Options{KernelBTF: bad}); err == nil || !strings.Contains(err.Error(), "load kernel BTF") {
		t.Errorf("invalid BTF file: %v", err)
	}
}

func TestBPFLoadAndAttach(t *testing.T) {
	requireBPF(t)

	p, err := Load(Options{MaxFlows: 1024, RTTSampleRate: 1})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	if f := unexpectedFailures(p, AttachAuto); len(f) > 0 {
		t.Errorf("Failures() = %v, want none", f)
	}
	hooks := map[string]string{}
	for _, i := range p.Info() {
		hooks[i.Hook] = i.AttachType
	}
	want := []string{
		"tcp:tcp_retransmit_skb", "sock:inet_sock_set_state", "tcp:tcp_probe",
		"tcp:tcp_send_reset", "tcp:tcp_receive_reset",
	}
	if kernelHasDropReasons() {
		want = append(want, "skb:kfree_skb")
	} else if _, ok := hooks["skb:kfree_skb"]; ok {
		t.Error("drops attached on a kernel without drop reasons")
	}
	wantType := "tp_btf"
	if !kernelHasTracing() {
		wantType = "raw_tp"
	}
	for _, want := range want {
		if hooks[want] != wantType {
			t.Errorf("hook %s not attached as %s: %v", want, wantType, hooks)
		}
	}
	if _, err := p.Retransmits(); err != nil {
		t.Errorf("Retransmits() on a fresh map: %v", err)
	}
	if _, err := p.Connections(); err != nil {
		t.Errorf("Connections() on a fresh map: %v", err)
	}
	if _, err := p.ConnectLatency(); err != nil {
		t.Errorf("ConnectLatency() on a fresh map: %v", err)
	}
}

func TestBPFRTTDisabled(t *testing.T) {
	requireBPF(t)

	p, err := Load(Options{MaxFlows: 1024, RTTSampleRate: 0})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	for _, i := range p.Info() {
		if i.Hook == "tcp:tcp_probe" {
			t.Errorf("RTT program attached with RTTSampleRate 0: %+v", i)
		}
	}
	if h, err := p.RTT(); err != nil || h != nil {
		t.Errorf("RTT() = %v, %v; want nil, nil", h, err)
	}
}

func TestBPFRTTMatchesInjectedDelay(t *testing.T) {
	forEachModeAndFamily(t, testBPFRTTMatchesInjectedDelay)
}

func testBPFRTTMatchesInjectedDelay(t *testing.T, p *Programs, fam family) {

	// 10ms on loopback delays both directions: the RTT is about 20ms.
	if out, err := exec.Command("tc", "qdisc", "add", "dev", "lo", "root", "netem", "delay", "10ms").CombinedOutput(); err != nil {
		t.Skipf("tc netem not available: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tc", "qdisc", "del", "dev", "lo", "root").Run() })

	ln, err := net.Listen(fam.network, fam.listen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c) // echo
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	conn, err := net.Dial(fam.network, ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	buf := make([]byte, 64)
	const roundTrips = 100
	start := time.Now()
	for range roundTrips { // request/response round trips feed the RTT estimator
		if _, err := conn.Write(buf); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(conn, buf); err != nil {
			t.Fatal(err)
		}
	}

	hists, err := p.RTT()
	if err != nil {
		t.Fatal(err)
	}
	var client hist.Hist
	for _, h := range hists {
		if h.Key.RemotePort == port && h.Key.Remote == fam.ip {
			client.Add(h.Value)
		}
	}
	if client.Count() == 0 {
		t.Fatalf("no RTT samples for the client side of port %d (%d flows seen)", port, len(hists))
	}
	// netem adds its own timer latency on top of the configured delay (several ms in VMs), so
	// compare with the round-trip time the application observed rather than with 20ms.
	appRTT := time.Since(start).Seconds() / roundTrips
	mean := client.Sum() / float64(client.Count())
	t.Logf("client RTT: %d samples, kernel mean %.1fms, application round trip %.1fms",
		client.Count(), mean*1000, appRTT*1000)
	if mean < 0.016 {
		t.Errorf("kernel RTT %.1fms is below the injected 20ms", mean*1000)
	}
	if mean < appRTT*0.8 || mean > appRTT*1.2 {
		t.Errorf("kernel RTT %.1fms, want application round trip %.1fms ±20%%", mean*1000, appRTT*1000)
	}
}

func TestBPFCountsResets(t *testing.T) {
	forEachModeAndFamily(t, testBPFCountsResets)
}

func testBPFCountsResets(t *testing.T, p *Programs, fam family) {

	ln, err := net.Listen(fam.network, fam.listen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	conn, err := net.Dial(fam.network, ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	srv := <-accepted
	t.Cleanup(func() { _ = srv.Close() })

	// SO_LINGER 0 makes close() abort the connection with a RST.
	if err := conn.(*net.TCPConn).SetLinger(0); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	_ = srv.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = srv.Read(make([]byte, 1)) // returns once the RST arrived
	time.Sleep(50 * time.Millisecond)

	counts, err := p.Resets()
	if err != nil {
		t.Fatal(err)
	}
	var clientSent, serverReceived uint64
	for _, c := range counts {
		switch {
		case c.Key.Remote != fam.ip:
		case c.Key.RemotePort == port && flow.ResetDirection(c.Key.Tag) == flow.ResetSent:
			clientSent += c.Value
		case c.Key.LocalPort == port && flow.ResetDirection(c.Key.Tag) == flow.ResetReceived:
			serverReceived += c.Value
		}
	}
	if clientSent != 1 || serverReceived != 1 {
		for _, c := range counts {
			t.Logf("seen: %s = %d", c.Key, c.Value)
		}
		t.Errorf("client sent %d, server received %d resets; want 1 and 1", clientSent, serverReceived)
	}
}

// TestBPFDualStackIsUnmapped checks that an IPv4 client of a dual-stack IPv6 listener is
// reported with plain IPv4 addresses, not ::ffff:a.b.c.d.
func TestBPFDualStackIsUnmapped(t *testing.T) {
	requireBPF(t)
	requireFamily(t, families[1])
	p := load(t, AttachTPBTF)

	ln, err := net.Listen("tcp", "[::]:0") // dual stack: accepts IPv4 as ::ffff:127.0.0.1
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan struct{})
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
		}
		close(accepted)
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	conn, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	<-accepted
	_ = conn.Close()
	time.Sleep(50 * time.Millisecond)

	conns, err := p.Connections()
	if err != nil {
		t.Fatal(err)
	}
	loopback := netip.MustParseAddr("127.0.0.1")
	for _, c := range conns {
		if c.Key.LocalPort == port && flow.ConnEvent(c.Key.Tag) == flow.ConnOpened {
			if c.Key.Local != loopback || c.Key.Remote != loopback {
				t.Errorf("server side reported as %s, want plain IPv4 addresses", c.Key)
			}
			return
		}
	}
	for _, c := range conns {
		t.Logf("seen: %s = %d", c.Key, c.Value)
	}
	t.Errorf("no server-side open counted on port %d", port)
}

func TestBPFEnumsMatchGo(t *testing.T) {
	results := map[flow.ConnectResult]connectConnectResult{
		flow.ConnectOK:          connectConnectResultCONNECT_OK,
		flow.ConnectRefused:     connectConnectResultCONNECT_REFUSED,
		flow.ConnectTimeout:     connectConnectResultCONNECT_TIMEOUT,
		flow.ConnectUnreachable: connectConnectResultCONNECT_UNREACHABLE,
		flow.ConnectCanceled:    connectConnectResultCONNECT_CANCELED,
		flow.ConnectError:       connectConnectResultCONNECT_ERROR,
	}
	for g, c := range results {
		if uint32(g) != uint32(c) {
			t.Errorf("flow.ConnectResult %s = %d, C value %d", g, g, c)
		}
	}
	if uint32(flow.ResetSent) != uint32(resetResetDirectionRESET_SENT) ||
		uint32(flow.ResetReceived) != uint32(resetResetDirectionRESET_RECEIVED) {
		t.Error("flow.ResetDirection does not match enum reset_direction")
	}
	if uint32(flow.ConnOpened) != uint32(connectConnEventCONN_OPENED) ||
		uint32(flow.ConnClosed) != uint32(connectConnEventCONN_CLOSED) {
		t.Error("flow.ConnEvent does not match enum conn_event")
	}
}

func TestBPFConnectLatencyAndConnections(t *testing.T) {
	forEachModeAndFamily(t, testBPFConnectLatencyAndConnections)
}

func testBPFConnectLatencyAndConnections(t *testing.T, p *Programs, fam family) {

	ln, err := net.Listen(fam.network, fam.listen)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	const dials = 3
	for range dials {
		c, err := net.Dial(fam.network, ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Read(make([]byte, 1)) // wait for the server to close
		_ = c.Close()
	}

	// A port nobody listens on: the kernel answers the SYN with a reset.
	_ = ln.Close()
	if c, err := net.Dial(fam.network, ln.Addr().String()); err == nil {
		_ = c.Close()
		t.Fatal("dial to a closed port succeeded")
	}
	time.Sleep(100 * time.Millisecond)

	lat, err := p.ConnectLatency()
	if err != nil {
		t.Fatal(err)
	}
	byResult := map[flow.ConnectResult]uint64{}
	for _, h := range lat {
		if h.Key.RemotePort == port && h.Key.Remote == fam.ip && h.Key.Local == fam.ip {
			byResult[flow.ConnectResult(h.Key.Tag)] += h.Value.Count()
		}
	}
	if byResult[flow.ConnectOK] != dials || byResult[flow.ConnectRefused] != 1 {
		t.Errorf("connect latency by result = %v, want %d ok and 1 refused", byResult, dials)
	}

	conns, err := p.Connections()
	if err != nil {
		t.Fatal(err)
	}
	var clientOpened, serverOpened, closed uint64
	for _, c := range conns {
		switch {
		case c.Key.RemotePort == port && flow.ConnEvent(c.Key.Tag) == flow.ConnOpened:
			clientOpened += c.Value
		case c.Key.LocalPort == port && flow.ConnEvent(c.Key.Tag) == flow.ConnOpened:
			serverOpened += c.Value
		case (c.Key.RemotePort == port || c.Key.LocalPort == port) && flow.ConnEvent(c.Key.Tag) == flow.ConnClosed:
			closed += c.Value
		}
	}
	// The kernel zeroes the client's ephemeral port, so all dials share one entry per side.
	var clientKeys, serverKeys int
	for _, c := range conns {
		if flow.ConnEvent(c.Key.Tag) != flow.ConnOpened {
			continue
		}
		switch {
		case c.Key.RemotePort == port:
			clientKeys++
			if c.Key.LocalPort != 0 {
				t.Errorf("client key %s keeps its ephemeral port", c.Key)
			}
		case c.Key.LocalPort == port:
			serverKeys++
			if c.Key.RemotePort != 0 {
				t.Errorf("server key %s keeps the client's ephemeral port", c.Key)
			}
		}
	}
	if clientKeys != 1 || serverKeys != 1 {
		t.Errorf("%d client and %d server entries for %d connections, want 1 and 1", clientKeys, serverKeys, dials)
	}
	if clientOpened != dials || serverOpened != dials || closed != 2*dials {
		for _, c := range conns {
			t.Logf("seen: %s = %d", c.Key, c.Value)
		}
		t.Errorf("opened client=%d server=%d closed=%d, want %d, %d, %d",
			clientOpened, serverOpened, closed, dials, dials, 2*dials)
	}
}

func TestBPFCountsRetransmitsUnderPacketLoss(t *testing.T) {
	forEachModeAndFamily(t, testBPFCountsRetransmitsUnderPacketLoss)
}

func testBPFCountsRetransmitsUnderPacketLoss(t *testing.T, p *Programs, fam family) {

	// Drop 10% of packets on loopback so TCP has to retransmit. Loss applies to both directions,
	// so higher rates can stall the connection in retransmit back-off for many seconds.
	if out, err := exec.Command("tc", "qdisc", "add", "dev", "lo", "root", "netem", "loss", "10%").CombinedOutput(); err != nil {
		t.Skipf("tc netem not available: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tc", "qdisc", "del", "dev", "lo", "root").Run() })

	ln, err := net.Listen(fam.network, fam.listen)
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

	conn := dialWithRetry(t, fam.network, ln.Addr().String())
	t.Cleanup(func() { _ = conn.Close() })

	payload := make([]byte, 64*1024)
	deadline := time.Now().Add(20 * time.Second)
	loopback := fam.ip

	var counts []flow.Count
	for time.Now().Before(deadline) {
		// A write may block while TCP backs off; that is fine, keep checking the counters.
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		if _, err := conn.Write(payload); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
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
func dialWithRetry(t *testing.T, network, addr string) net.Conn {
	t.Helper()
	var lastErr error
	for range 10 {
		c, err := net.DialTimeout(network, addr, 3*time.Second)
		if err == nil {
			return c
		}
		lastErr = err
	}
	t.Fatalf("dial %s: %v", addr, lastErr)
	return nil
}
