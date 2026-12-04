//go:build !linux

package bpf

import "github.com/mehdi124/tcplens/internal/flow"

// Programs is a stub on operating systems without eBPF; Load always fails.
type Programs struct{}

// Load returns ErrUnsupportedOS.
func Load(Options) (*Programs, error) { return nil, ErrUnsupportedOS }

// Info returns nothing.
func (*Programs) Info() []ProgramInfo { return nil }

// Retransmits returns ErrUnsupportedOS.
func (*Programs) Retransmits() ([]flow.Count, error) { return nil, ErrUnsupportedOS }

// Close does nothing.
func (*Programs) Close() error { return nil }
