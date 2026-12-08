package bpf

import (
	"errors"
	"fmt"
)

// Defaults for Options.
const (
	DefaultMaxFlows      = 65536
	DefaultRTTSampleRate = 8
)

// Options configures how programs are loaded.
type Options struct {
	// MaxFlows sets the size of per-flow LRU maps. Older flows are evicted when it is reached.
	MaxFlows uint32
	// RTTSampleRate samples one received segment in RTTSampleRate for RTT. 0 disables RTT.
	RTTSampleRate uint32
	// AttachMode chooses the hook type: AttachAuto (default) tries tp_btf and falls back to
	// fentry, AttachTPBTF and AttachFentry use only that type.
	AttachMode AttachMode
}

// AttachMode selects which kind of kernel hook programs attach to.
type AttachMode string

// Attach modes.
const (
	AttachAuto   AttachMode = "auto"
	AttachTPBTF  AttachMode = "tp_btf"
	AttachFentry AttachMode = "fentry"
)

// ParseAttachMode validates an attach mode name. The empty string means AttachAuto.
func ParseAttachMode(s string) (AttachMode, error) {
	switch m := AttachMode(s); m {
	case "", AttachAuto:
		return AttachAuto, nil
	case AttachTPBTF, AttachFentry:
		return m, nil
	default:
		return "", fmt.Errorf("unknown attach mode %q: want auto, tp_btf or fentry", s)
	}
}

// allows reports whether hooks of the given type may be used.
func (m AttachMode) allows(attachType string) bool {
	return m == "" || m == AttachAuto || string(m) == attachType
}

// ProgramInfo describes one attached program, exported as tcplens_agent_bpf_program_info.
type ProgramInfo struct {
	Program    string
	Hook       string
	AttachType string
}

// FeatureError reports a feature that could not be loaded. The agent keeps running without it.
type FeatureError struct {
	Feature string
	Err     error
}

func (e FeatureError) Error() string { return fmt.Sprintf("feature %s: %v", e.Feature, e.Err) }
func (e FeatureError) Unwrap() error { return e.Err }

// Feature names.
const (
	FeatureRetransmits = "retransmits"
	FeatureConnections = "connections"
	FeatureRTT         = "rtt"
	FeatureResets      = "resets"
	FeatureDrops       = "drops"
)

var (
	// ErrUnsupportedOS is returned when the agent runs on an operating system without eBPF.
	ErrUnsupportedOS = errors.New("tcplens-agent requires Linux with eBPF support")

	// ErrNoBTF is returned when the kernel does not expose BTF type information.
	ErrNoBTF = errors.New("kernel BTF not found at /sys/kernel/btf/vmlinux: tcplens needs a kernel built " +
		"with CONFIG_DEBUG_INFO_BTF=y (see docs/getting-started.md#troubleshooting)")

	// ErrNoTracing is returned when the kernel cannot run BPF tracing programs.
	ErrNoTracing = errors.New("kernel does not support BPF tracing programs (tp_btf/fentry): " +
		"tcplens needs Linux 5.8 or newer")

	// ErrNoFeatures is returned when not a single feature could be loaded.
	ErrNoFeatures = errors.New("no eBPF feature could be loaded")
)
