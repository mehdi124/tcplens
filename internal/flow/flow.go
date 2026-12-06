// Package flow defines the TCP flow types shared by the BPF loader, the collector and the
// metrics exporter. It has no dependency on the kernel, so everything here is unit testable.
package flow

import (
	"fmt"
	"net/netip"

	"github.com/mehdi124/tcplens/internal/hist"
)

// Key identifies a TCP flow from the point of view of the local socket.
type Key struct {
	Local      netip.Addr
	Remote     netip.Addr
	LocalPort  uint16
	RemotePort uint16
	// Tag splits a flow further and depends on the map it was read from: a State for
	// retransmits, a ConnectResult for connect latency, a ConnEvent for connection counters
	// and a ResetDirection for resets.
	Tag uint8
	// Cgroup is the cgroup v2 id of the socket, 0 if unknown. It identifies the local container.
	Cgroup uint64
}

// String formats the flow as "local:port -> remote:port [tag]".
func (k Key) String() string {
	return fmt.Sprintf("%s -> %s [%d]",
		netip.AddrPortFrom(k.Local, k.LocalPort), netip.AddrPortFrom(k.Remote, k.RemotePort), k.Tag)
}

// Count is a counter value for one flow, already summed across CPUs.
type Count struct {
	Key   Key
	Value uint64
}

// HistCount is a latency histogram for one flow, already summed across CPUs.
type HistCount struct {
	Key   Key
	Value hist.Hist
}

// State is a Linux TCP socket state (include/net/tcp_states.h).
type State uint8

// TCP states as numbered by the kernel.
const (
	StateEstablished State = iota + 1
	StateSynSent
	StateSynRecv
	StateFinWait1
	StateFinWait2
	StateTimeWait
	StateClose
	StateCloseWait
	StateLastAck
	StateListen
	StateClosing
	StateNewSynRecv
)

var stateNames = [...]string{
	StateEstablished: "ESTABLISHED",
	StateSynSent:     "SYN_SENT",
	StateSynRecv:     "SYN_RECV",
	StateFinWait1:    "FIN_WAIT1",
	StateFinWait2:    "FIN_WAIT2",
	StateTimeWait:    "TIME_WAIT",
	StateClose:       "CLOSE",
	StateCloseWait:   "CLOSE_WAIT",
	StateLastAck:     "LAST_ACK",
	StateListen:      "LISTEN",
	StateClosing:     "CLOSING",
	StateNewSynRecv:  "NEW_SYN_RECV",
}

// String returns the kernel name of the state, or "UNKNOWN" for values outside the known range.
func (s State) String() string {
	if int(s) < len(stateNames) && stateNames[s] != "" {
		return stateNames[s]
	}
	return "UNKNOWN"
}

// ConnectResult is the outcome of a connect() call. It matches enum connect_result in
// bpf/connect.bpf.c.
type ConnectResult uint8

// Connect results.
const (
	ConnectOK ConnectResult = iota + 1
	ConnectRefused
	ConnectTimeout
	ConnectUnreachable
	ConnectCanceled
	ConnectError
)

var connectResultNames = [...]string{
	ConnectOK:          "ok",
	ConnectRefused:     "refused",
	ConnectTimeout:     "timeout",
	ConnectUnreachable: "unreachable",
	ConnectCanceled:    "canceled",
	ConnectError:       "error",
}

// String returns the result label value, or "error" for unknown values.
func (r ConnectResult) String() string {
	if int(r) < len(connectResultNames) && connectResultNames[r] != "" {
		return connectResultNames[r]
	}
	return "error"
}

// ConnEvent is a connection lifecycle event. It matches enum conn_event in bpf/connect.bpf.c.
type ConnEvent uint8

// Connection events.
const (
	ConnOpened ConnEvent = iota + 1
	ConnClosed
)

// ResetDirection tells whether a reset was sent or received. It matches enum reset_direction
// in bpf/reset.bpf.c.
type ResetDirection uint8

// Reset directions.
const (
	ResetSent ResetDirection = iota + 1
	ResetReceived
)

// String returns the direction label value, or "unknown".
func (d ResetDirection) String() string {
	switch d {
	case ResetSent:
		return "sent"
	case ResetReceived:
		return "received"
	default:
		return "unknown"
	}
}
