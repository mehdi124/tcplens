//go:build linux

package bpf

import (
	"errors"
	"fmt"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/btf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/rlimit"

	"github.com/mehdi124/tcplens/internal/flow"
)

// Programs holds the loaded eBPF objects and their kernel attachments.
type Programs struct {
	retransmit retransmitObjects
	links      []link.Link
	info       []ProgramInfo
}

// Load checks kernel support, loads all programs and attaches them. Call Close to detach.
func Load(opts Options) (_ *Programs, err error) {
	opts = opts.withDefaults()

	if _, err := btf.LoadKernelSpec(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoBTF, err)
	}
	// Kernels before 5.11 account BPF memory against RLIMIT_MEMLOCK.
	if err := rlimit.RemoveMemlock(); err != nil {
		return nil, fmt.Errorf("remove memlock limit: %w", err)
	}

	p := &Programs{}
	defer func() {
		if err != nil {
			_ = p.Close()
		}
	}()

	spec, err := loadRetransmit()
	if err != nil {
		return nil, fmt.Errorf("load retransmit spec: %w", err)
	}
	spec.Maps["retransmits"].MaxEntries = opts.MaxFlows
	if err := spec.LoadAndAssign(&p.retransmit, nil); err != nil {
		return nil, fmt.Errorf("load retransmit program: %w", verifierDetail(err))
	}

	l, err := link.AttachTracing(link.TracingOptions{Program: p.retransmit.HandleRetransmit})
	if err != nil {
		return nil, fmt.Errorf("attach tp_btf tcp:tcp_retransmit_skb: %w", err)
	}
	p.links = append(p.links, l)
	p.info = append(p.info, ProgramInfo{Program: "retransmit", Hook: "tcp:tcp_retransmit_skb", AttachType: "tp_btf"})

	return p, nil
}

// Info describes the attached programs.
func (p *Programs) Info() []ProgramInfo {
	return append([]ProgramInfo(nil), p.info...)
}

// Retransmits returns the retransmit counter of every flow in the map, summed across CPUs.
func (p *Programs) Retransmits() ([]flow.Count, error) {
	var (
		key    retransmitFlowKey
		values []uint64
		counts []flow.Count
	)
	iter := p.retransmit.Retransmits.Iterate()
	for iter.Next(&key, &values) {
		k, ok := decodeKey(key.Saddr, key.Daddr, key.Lport, key.Rport, key.Family, key.State)
		if !ok {
			continue
		}
		counts = append(counts, flow.Count{Key: k, Value: sumPerCPU(values)})
	}
	if err := iter.Err(); err != nil {
		return nil, fmt.Errorf("iterate retransmits map: %w", err)
	}
	return counts, nil
}

// Close detaches all programs and frees their maps.
func (p *Programs) Close() error {
	errs := make([]error, 0, len(p.links)+1)
	for _, l := range p.links {
		errs = append(errs, l.Close())
	}
	p.links = nil
	errs = append(errs, p.retransmit.Close())
	return errors.Join(errs...)
}

func (o Options) withDefaults() Options {
	if o.MaxFlows == 0 {
		o.MaxFlows = DefaultMaxFlows
	}
	return o
}

// verifierDetail expands verifier errors so the full log reaches the user.
func verifierDetail(err error) error {
	var ve *ebpf.VerifierError
	if errors.As(err, &ve) {
		return &verboseVerifierError{ve}
	}
	return err
}

// verboseVerifierError prints the whole verifier log and still unwraps to *ebpf.VerifierError.
type verboseVerifierError struct{ ve *ebpf.VerifierError }

func (e *verboseVerifierError) Error() string { return fmt.Sprintf("%+v", e.ve) }
func (e *verboseVerifierError) Unwrap() error { return e.ve }
