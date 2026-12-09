package bpf

import "errors"

// XDPOptions configures the optional XDP packet filter.
type XDPOptions struct {
	// Interfaces to attach to, by name. Required.
	Interfaces []string
	// RateLimit is the most packets per second accepted from one source address, counted in
	// 1-second windows. 0 disables rate limiting.
	RateLimit uint64
	// DryRun counts what would be dropped but passes every packet.
	DryRun bool
}

// XDPCount is the number of packets one interface gave one verdict.
type XDPCount struct {
	Interface string
	Verdict   string // passed, blocked or rate_limited
	Packets   uint64
}

// XDP verdicts.
const (
	XDPPassed      = "passed"
	XDPBlocked     = "blocked"
	XDPRateLimited = "rate_limited"
)

// ErrNoXDPInterfaces is returned when XDPOptions names no interface.
var ErrNoXDPInterfaces = errors.New("no interface to attach the XDP filter to")
