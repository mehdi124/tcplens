package bpf

import (
	"net/netip"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

// Address families as stored in flow_key.family (see bpf/common.h).
const (
	afInet  = 2
	afInet6 = 10
)

// decodeKey converts the raw fields of a kernel flow_key into a flow.Key.
// ok is false for address families tcplens does not track.
func decodeKey(saddr, daddr [16]byte, lport, rport uint16, family, state uint8) (flow.Key, bool) {
	var local, remote netip.Addr
	switch family {
	case afInet:
		local = netip.AddrFrom4([4]byte(saddr[:4]))
		remote = netip.AddrFrom4([4]byte(daddr[:4]))
	case afInet6:
		local = netip.AddrFrom16(saddr).Unmap()
		remote = netip.AddrFrom16(daddr).Unmap()
	default:
		return flow.Key{}, false
	}
	return flow.Key{
		Local:      local,
		Remote:     remote,
		LocalPort:  lport,
		RemotePort: rport,
		State:      flow.State(state),
	}, true
}

// sumPerCPU adds up the per-CPU values of one map entry.
func sumPerCPU(values []uint64) uint64 {
	var total uint64
	for _, v := range values {
		total += v
	}
	return total
}

// sumHists adds up the per-CPU histograms of one map entry. Kernel struct hist has the same
// memory layout as hist.Hist, so map values are read straight into it.
func sumHists(values []hist.Hist) hist.Hist {
	var total hist.Hist
	for _, v := range values {
		total.Add(v)
	}
	return total
}
