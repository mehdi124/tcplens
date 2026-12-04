package bpf

import (
	"net/netip"
	"testing"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

func addr16(s string) [16]byte {
	a := netip.MustParseAddr(s)
	if a.Is4() {
		var b [16]byte
		v4 := a.As4()
		copy(b[:], v4[:])
		return b
	}
	return a.As16()
}

func TestDecodeKey(t *testing.T) {
	tests := []struct {
		name   string
		saddr  string
		daddr  string
		family uint8
		want   flow.Key
		wantOK bool
	}{
		{
			name: "ipv4", saddr: "10.1.2.3", daddr: "192.168.0.9", family: afInet, wantOK: true,
			want: flow.Key{
				Local: netip.MustParseAddr("10.1.2.3"), Remote: netip.MustParseAddr("192.168.0.9"),
				LocalPort: 45000, RemotePort: 443, Tag: uint8(flow.StateEstablished),
			},
		},
		{
			name: "ipv6", saddr: "2001:db8::1", daddr: "2001:db8::2", family: afInet6, wantOK: true,
			want: flow.Key{
				Local: netip.MustParseAddr("2001:db8::1"), Remote: netip.MustParseAddr("2001:db8::2"),
				LocalPort: 45000, RemotePort: 443, Tag: uint8(flow.StateEstablished),
			},
		},
		{
			name: "ipv4-mapped ipv6 is unmapped", saddr: "::ffff:10.0.0.1", daddr: "::ffff:10.0.0.2", family: afInet6, wantOK: true,
			want: flow.Key{
				Local: netip.MustParseAddr("10.0.0.1"), Remote: netip.MustParseAddr("10.0.0.2"),
				LocalPort: 45000, RemotePort: 443, Tag: uint8(flow.StateEstablished),
			},
		},
		{name: "unknown family", saddr: "10.0.0.1", daddr: "10.0.0.2", family: 1, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := decodeKey(rawFlowKey{
				Saddr: addr16(tt.saddr), Daddr: addr16(tt.daddr), Lport: 45000, Rport: 443,
				Family: tt.family, Tag: uint8(flow.StateEstablished),
			})
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Errorf("decodeKey() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSumPerCPU(t *testing.T) {
	if got := sumPerCPU(nil); got != 0 {
		t.Errorf("sumPerCPU(nil) = %d, want 0", got)
	}
	if got := sumPerCPU([]uint64{1, 0, 5, 2}); got != 8 {
		t.Errorf("sumPerCPU = %d, want 8", got)
	}
}

func TestSumHists(t *testing.T) {
	var a, b hist.Hist
	a.Record(5)
	b.Record(5)
	b.Record(900)
	got := sumHists([]hist.Hist{a, b, {}})
	if got.Count() != 3 || got.SumMicros != 910 || got.Slots[2] != 2 {
		t.Errorf("sumHists = %+v", got)
	}
}
