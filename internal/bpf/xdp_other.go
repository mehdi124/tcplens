//go:build !linux

package bpf

import "github.com/mehdi124/tcplens/internal/xdprules"

// XDP is a stub on operating systems without eBPF; LoadXDP always fails.
type XDP struct{}

// LoadXDP returns ErrUnsupportedOS.
func LoadXDP(XDPOptions) (*XDP, error) { return nil, ErrUnsupportedOS }

// SetRules returns ErrUnsupportedOS.
func (*XDP) SetRules([]xdprules.Rule) error { return ErrUnsupportedOS }

// Rules returns 0.
func (*XDP) Rules() int { return 0 }

// Counts returns ErrUnsupportedOS.
func (*XDP) Counts() ([]XDPCount, error) { return nil, ErrUnsupportedOS }

// Close does nothing.
func (*XDP) Close() error { return nil }
