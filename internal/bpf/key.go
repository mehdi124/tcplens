package bpf

import (
	"net/netip"
	"structs"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

// Address families as stored in flow_key.family (see bpf/common.h).
const (
	afInet  = 2
	afInet6 = 10
)

// rawFlowKey has the memory layout of struct flow_key in bpf/common.h. Every per-flow map uses
// it, so one Go type reads them all; loader_linux.go checks it against the generated types.
type rawFlowKey struct {
	_        structs.HostLayout
	Saddr    [16]uint8
	Daddr    [16]uint8
	Lport    uint16
	Rport    uint16
	Family   uint8
	Tag      uint8
	Pad      [2]uint8
	CgroupId uint64 //nolint:revive // must match the name bpf2go generates
}

// decodeKey converts a kernel flow_key into a flow.Key.
// ok is false for address families tcplens does not track.
func decodeKey(k rawFlowKey) (flow.Key, bool) {
	var local, remote netip.Addr
	switch k.Family {
	case afInet:
		local = netip.AddrFrom4([4]byte(k.Saddr[:4]))
		remote = netip.AddrFrom4([4]byte(k.Daddr[:4]))
	case afInet6:
		local = netip.AddrFrom16(k.Saddr).Unmap()
		remote = netip.AddrFrom16(k.Daddr).Unmap()
	default:
		return flow.Key{}, false
	}
	return flow.Key{
		Local:      local,
		Remote:     remote,
		LocalPort:  k.Lport,
		RemotePort: k.Rport,
		Tag:        k.Tag,
		Cgroup:     k.CgroupId,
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
