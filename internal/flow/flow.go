// Package flow defines the TCP flow types shared by the BPF loader, the collector and the
// metrics exporter. It has no dependency on the kernel, so everything here is unit testable.
package flow

import (
	"fmt"
	"net/netip"
)

// Key identifies a TCP flow from the point of view of the local socket.
type Key struct {
	Local      netip.Addr
	Remote     netip.Addr
	LocalPort  uint16
	RemotePort uint16
	State      State
}

// String formats the flow as "local:port -> remote:port (STATE)".
func (k Key) String() string {
	return fmt.Sprintf("%s -> %s (%s)",
		netip.AddrPortFrom(k.Local, k.LocalPort), netip.AddrPortFrom(k.Remote, k.RemotePort), k.State)
}

// Count is a counter value for one flow, already summed across CPUs.
type Count struct {
	Key   Key
	Value uint64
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
