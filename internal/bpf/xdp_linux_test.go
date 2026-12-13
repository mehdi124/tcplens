//go:build linux

package bpf

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/cilium/ebpf"

	"github.com/mehdi124/tcplens/internal/xdprules"
)

const (
	xdpDrop = 1
	xdpPass = 2
)

// packet builds an Ethernet frame with an IP header from src, optionally VLAN tagged.
func packet(src netip.Addr, vlan bool) []byte {
	eth := make([]byte, 12)
	if vlan {
		eth = binary.BigEndian.AppendUint16(eth, 0x8100)
		eth = binary.BigEndian.AppendUint16(eth, 42)
	}
	if src.Is4() {
		eth = binary.BigEndian.AppendUint16(eth, 0x0800)
		ip := make([]byte, 20)
		ip[0] = 0x45
		ip[9] = 17
		copy(ip[12:], src.AsSlice())
		copy(ip[16:], []byte{10, 0, 0, 1})
		return append(eth, ip...)
	}
	eth = binary.BigEndian.AppendUint16(eth, 0x86DD)
	ip := make([]byte, 40)
	ip[0] = 0x60
	ip[6] = 17
	copy(ip[8:], src.AsSlice())
	return append(eth, ip...)
}

func loadTestXDP(t *testing.T, opts XDPOptions) *XDP {
	t.Helper()
	requireBPF(t)
	opts.Interfaces = []string{"lo"}
	x, err := LoadXDP(opts)
	if errors.Is(err, ebpf.ErrNotSupported) {
		t.Skipf("XDP links need Linux 5.9: %v", err) // as docs/features/xdp.md says
	}
	if err != nil {
		t.Fatalf("LoadXDP: %v", err)
	}
	t.Cleanup(func() {
		if err := x.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return x
}

func runXDP(t *testing.T, x *XDP, pkt []byte) uint32 {
	t.Helper()
	ret, err := x.objs.XdpFilter.Run(&ebpf.RunOptions{Data: pkt})
	if err != nil {
		t.Fatalf("run XDP program: %v", err)
	}
	return ret
}

func verdicts(t *testing.T, x *XDP) map[string]uint64 {
	t.Helper()
	counts, err := x.Counts()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]uint64{}
	for _, c := range counts {
		out[c.Verdict] += c.Packets
	}
	return out
}

func TestBPFXDPRules(t *testing.T) {
	x := loadTestXDP(t, XDPOptions{})
	rules, err := xdprules.Parse(strings.NewReader(`
block 203.0.113.0/24
allow 203.0.113.128/25
block 2001:db8::/32
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := x.SetRules(rules); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		src  string
		vlan bool
		want uint32
	}{
		{"203.0.113.5", false, xdpDrop},
		{"203.0.113.5", true, xdpDrop},
		{"203.0.113.200", false, xdpPass}, // longer allow prefix wins
		{"198.51.100.1", false, xdpPass},
		{"2001:db8::1", false, xdpDrop},
		{"2001:db9::1", false, xdpPass},
	} {
		if got := runXDP(t, x, packet(netip.MustParseAddr(tc.src), tc.vlan)); got != tc.want {
			t.Errorf("%s (vlan %v): action %d, want %d", tc.src, tc.vlan, got, tc.want)
		}
	}
	if got := runXDP(t, x, make([]byte, 60)); got != xdpPass { // not IP
		t.Errorf("non-IP frame: action %d, want pass", got)
	}
	v := verdicts(t, x)
	if v[XDPBlocked] != 3 || v[XDPPassed] != 4 {
		t.Errorf("verdicts = %v, want 3 blocked and 4 passed", v)
	}

	// Replacing the rules removes the old ones.
	if err := x.SetRules(nil); err != nil || x.Rules() != 0 {
		t.Fatalf("SetRules(nil) = %v, rules %d", err, x.Rules())
	}
	if got := runXDP(t, x, packet(netip.MustParseAddr("203.0.113.5"), false)); got != xdpPass {
		t.Errorf("after clearing the rules: action %d, want pass", got)
	}
}

func TestBPFXDPRateLimit(t *testing.T) {
	x := loadTestXDP(t, XDPOptions{RateLimit: 5})
	rules, _ := xdprules.Parse(strings.NewReader("allow 192.0.2.1\n"))
	if err := x.SetRules(rules); err != nil {
		t.Fatal(err)
	}
	limited := packet(netip.MustParseAddr("198.51.100.9"), false)
	var passed, dropped int
	for range 8 {
		switch runXDP(t, x, limited) {
		case xdpPass:
			passed++
		case xdpDrop:
			dropped++
		}
	}
	if passed != 5 || dropped != 3 {
		t.Errorf("passed %d, dropped %d; want 5 and 3 within one second", passed, dropped)
	}
	exempt := packet(netip.MustParseAddr("192.0.2.1"), false)
	for range 8 {
		if got := runXDP(t, x, exempt); got != xdpPass {
			t.Fatalf("allowed source rate limited: action %d", got)
		}
	}
	if v := verdicts(t, x); v[XDPRateLimited] != 3 {
		t.Errorf("verdicts = %v, want 3 rate_limited", v)
	}
}

func TestBPFXDPDryRun(t *testing.T) {
	x := loadTestXDP(t, XDPOptions{DryRun: true, RateLimit: 1})
	rules, _ := xdprules.Parse(strings.NewReader("block 203.0.113.0/24\n"))
	if err := x.SetRules(rules); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"203.0.113.1", "198.51.100.1", "198.51.100.1"} {
		if got := runXDP(t, x, packet(netip.MustParseAddr(src), false)); got != xdpPass {
			t.Errorf("dry run dropped %s", src)
		}
	}
	if v := verdicts(t, x); v[XDPBlocked] != 1 || v[XDPRateLimited] != 1 || v[XDPPassed] != 1 {
		t.Errorf("verdicts = %v, want one of each", v)
	}
}

func TestBPFXDPBadInterface(t *testing.T) {
	requireBPF(t)
	if _, err := LoadXDP(XDPOptions{Interfaces: []string{"tcplens-missing0"}}); err == nil {
		t.Error("attached to a missing interface")
	}
	if _, err := LoadXDP(XDPOptions{}); !errors.Is(err, ErrNoXDPInterfaces) {
		t.Errorf("no interfaces: %v", err)
	}
}

func TestBPFXDPDropsRealTraffic(t *testing.T) {
	x := loadTestXDP(t, XDPOptions{}) // attached to lo
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dial := func(src string) error {
		d := net.Dialer{Timeout: 300 * time.Millisecond, LocalAddr: &net.TCPAddr{IP: net.ParseIP(src)}}
		c, err := d.Dial("tcp4", ln.Addr().String())
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	if err := dial("127.0.0.5"); err != nil {
		t.Fatalf("dial before blocking: %v", err)
	}
	rules, _ := xdprules.Parse(strings.NewReader("block 127.0.0.5\n"))
	if err := x.SetRules(rules); err != nil {
		t.Fatal(err)
	}
	if err := dial("127.0.0.5"); err == nil {
		t.Error("connection from a blocked source succeeded")
	}
	if err := dial("127.0.0.6"); err != nil {
		t.Errorf("connection from another source failed: %v", err)
	}
	counts, _ := x.Counts()
	var blockedOnLo bool
	for _, c := range counts {
		blockedOnLo = blockedOnLo || (c.Interface == "lo" && c.Verdict == XDPBlocked && c.Packets > 0)
	}
	if !blockedOnLo {
		t.Errorf("no blocked packets counted on lo: %+v", counts)
	}
}
