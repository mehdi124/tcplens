//go:build !linux

package bpf

import "github.com/mehdi124/tcplens/internal/flow"

// Programs is a stub on operating systems without eBPF; Load always fails.
type Programs struct{}

// Load returns ErrUnsupportedOS.
func Load(Options) (*Programs, error) { return nil, ErrUnsupportedOS }

// Info returns nothing.
func (*Programs) Info() []ProgramInfo { return nil }

// Failures returns nothing.
func (*Programs) Failures() []FeatureError { return nil }

// Retransmits returns ErrUnsupportedOS.
func (*Programs) Retransmits() ([]flow.Count, error) { return nil, ErrUnsupportedOS }

// Connections returns ErrUnsupportedOS.
func (*Programs) Connections() ([]flow.Count, error) { return nil, ErrUnsupportedOS }

// Resets returns ErrUnsupportedOS.
func (*Programs) Resets() ([]flow.Count, error) { return nil, ErrUnsupportedOS }

// Drops returns ErrUnsupportedOS.
func (*Programs) Drops() ([]flow.Count, error) { return nil, ErrUnsupportedOS }

// RTT returns ErrUnsupportedOS.
func (*Programs) RTT() ([]flow.HistCount, error) { return nil, ErrUnsupportedOS }

// ConnectLatency returns ErrUnsupportedOS.
func (*Programs) ConnectLatency() ([]flow.HistCount, error) { return nil, ErrUnsupportedOS }

// DNS returns ErrUnsupportedOS.
func (*Programs) DNS() ([]flow.HistCount, error) { return nil, ErrUnsupportedOS }

// DNSTimeouts returns ErrUnsupportedOS.
func (*Programs) DNSTimeouts() ([]flow.Count, error) { return nil, ErrUnsupportedOS }

// Close does nothing.
func (*Programs) Close() error { return nil }
