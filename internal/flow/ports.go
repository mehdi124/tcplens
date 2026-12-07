package flow

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Role says which side of the connection the local socket is.
type Role string

// Roles of the local socket in a flow.
const (
	RoleClient  Role = "client"
	RoleServer  Role = "server"
	RoleUnknown Role = "unknown"
)

// EphemeralRangePath is where Linux exposes the local port range used for outgoing connections.
const EphemeralRangePath = "/proc/sys/net/ipv4/ip_local_port_range"

// EphemeralRange is the range of local ports the kernel picks for outgoing connections.
type EphemeralRange struct {
	Low, High uint16
}

// DefaultEphemeralRange is the Linux default (net.ipv4.ip_local_port_range).
var DefaultEphemeralRange = EphemeralRange{Low: 32768, High: 60999}

// Contains reports whether port is inside the range.
func (r EphemeralRange) Contains(port uint16) bool {
	return port >= r.Low && port <= r.High
}

// Classify returns the service port of a flow and the role of the local socket.
//
// The kernel programs decide the role of each socket and zero the client's ephemeral port:
// a zero remote port means the local socket is the server, a zero local port that it is the
// client. Flows with both ports set fall back to the port range: clients connect from an
// ephemeral port to a service port, so the side whose port is outside the ephemeral range is
// the server. When both or neither port is ephemeral the lower port is reported as the service
// port and the role is unknown.
func (r EphemeralRange) Classify(localPort, remotePort uint16) (servicePort uint16, role Role) {
	switch {
	case remotePort == 0 && localPort != 0:
		return localPort, RoleServer
	case localPort == 0 && remotePort != 0:
		return remotePort, RoleClient
	}
	localEph, remoteEph := r.Contains(localPort), r.Contains(remotePort)
	switch {
	case localEph && !remoteEph:
		return remotePort, RoleClient
	case remoteEph && !localEph:
		return localPort, RoleServer
	default:
		return min(localPort, remotePort), RoleUnknown
	}
}

// ParseEphemeralRange parses the contents of ip_local_port_range, e.g. "32768\t60999\n".
func ParseEphemeralRange(s string) (EphemeralRange, error) {
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return EphemeralRange{}, fmt.Errorf("parse port range %q: want two fields", s)
	}
	low, err := strconv.ParseUint(fields[0], 10, 16)
	if err != nil {
		return EphemeralRange{}, fmt.Errorf("parse port range low %q: %w", fields[0], err)
	}
	high, err := strconv.ParseUint(fields[1], 10, 16)
	if err != nil {
		return EphemeralRange{}, fmt.Errorf("parse port range high %q: %w", fields[1], err)
	}
	if low > high {
		return EphemeralRange{}, fmt.Errorf("parse port range %q: low %d > high %d", s, low, high)
	}
	return EphemeralRange{Low: uint16(low), High: uint16(high)}, nil
}

// LoadEphemeralRange reads the range from path. When the file does not exist (non-Linux hosts,
// restricted /proc) it returns DefaultEphemeralRange and no error.
func LoadEphemeralRange(path string) (EphemeralRange, error) {
	b, err := os.ReadFile(path) //nolint:gosec // path is an operator-configured /proc file, not user input
	if errors.Is(err, os.ErrNotExist) {
		return DefaultEphemeralRange, nil
	}
	if err != nil {
		return EphemeralRange{}, fmt.Errorf("read ephemeral port range: %w", err)
	}
	return ParseEphemeralRange(string(b))
}
