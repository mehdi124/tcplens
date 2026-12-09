package bpf

import (
	"errors"
	"fmt"
	"time"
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
	// AttachMode chooses the hook type: AttachAuto (default) tries tp_btf, then fentry, then
	// raw_tp; AttachTPBTF, AttachFentry and AttachRawTP use only that type.
	AttachMode AttachMode
	// KernelBTF is a BTF file describing the running kernel, or a directory holding
	// <kernel release>.btf files, for kernels built without CONFIG_DEBUG_INFO_BTF (from
	// BTFHub, for example). Empty uses the kernel's own BTF. With a BTF file only raw_tp hooks
	// can be used: tp_btf and fentry need BTF built into the kernel.
	KernelBTF string
	// DNS enables DNS request latency, which reads the headers of every packet the host sends
	// and receives. Off by default.
	DNS bool
}

// AttachMode selects which kind of kernel hook programs attach to.
type AttachMode string

// Attach modes.
const (
	AttachAuto   AttachMode = "auto"
	AttachTPBTF  AttachMode = "tp_btf"
	AttachFentry AttachMode = "fentry"
	AttachRawTP  AttachMode = "raw_tp"
)

// ParseAttachMode validates an attach mode name. The empty string means AttachAuto.
func ParseAttachMode(s string) (AttachMode, error) {
	switch m := AttachMode(s); m {
	case "", AttachAuto:
		return AttachAuto, nil
	case AttachTPBTF, AttachFentry, AttachRawTP:
		return m, nil
	default:
		return "", fmt.Errorf("unknown attach mode %q: want auto, tp_btf, fentry or raw_tp", s)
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
	FeatureDNS         = "dns"
)

// DNSTimeout is how long a DNS request waits for its response before it counts as timed out.
// It matches the default timeout of glibc's resolver.
const DNSTimeout = 5 * time.Second

var (
	// ErrUnsupportedOS is returned when the agent runs on an operating system without eBPF.
	ErrUnsupportedOS = errors.New("tcplens-agent requires Linux with eBPF support")

	// ErrNoBTF is returned when the kernel does not expose BTF type information.
	ErrNoBTF = errors.New("kernel BTF not found at /sys/kernel/btf/vmlinux: the kernel was built " +
		"without CONFIG_DEBUG_INFO_BTF=y; pass a BTF file for it with --kernel-btf " +
		"(see docs/features/btfhub.md)")

	// ErrNoTracing is returned when the kernel cannot run BPF tracing programs.
	ErrNoTracing = errors.New("kernel does not support BPF tracing programs (tp_btf/fentry/raw_tp): " +
		"tcplens needs Linux 5.4 or newer (see docs/compatibility.md)")

	// ErrNoFeatures is returned when not a single feature could be loaded.
	ErrNoFeatures = errors.New("no eBPF feature could be loaded")
)
