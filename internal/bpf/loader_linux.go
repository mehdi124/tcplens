//go:build linux

package bpf

import (
	"errors"
	"fmt"

	"os"
	"path/filepath"
	"strings"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/btf"
	"github.com/cilium/ebpf/features"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/rlimit"
	"golang.org/x/sys/unix"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

// The generated key types must stay identical to rawFlowKey; these conversions fail to compile
// if a C struct changes without the Go side.
var (
	_ = rawFlowKey(retransmitFlowKey{})
	_ = rawFlowKey(connectFlowKey{})
	_ = rawFlowKey(rttFlowKey{})
	_ = rawFlowKey(resetFlowKey{})
	_ = rawFlowKey(dropFlowKey{})
	_ = rawFlowKey(dnsFlowKey{})
	_ = hist.Hist{Slots: dnsHist{}.Slots, SumMicros: dnsHist{}.SumUs}
	_ = hist.Hist{Slots: connectHist{}.Slots, SumMicros: connectHist{}.SumUs}
)

// hook is one way to attach a program.
type hook struct {
	program    string // program name in the object
	target     string // category:tracepoint or kernel function, as exported in program info
	attachType string // "tp_btf", "fentry" or "raw_tp"
}

// feature is one object file: its maps and the programs to attach.
type feature struct {
	name     string
	spec     func() (*ebpf.CollectionSpec, error)
	flowMaps []string // maps sized by Options.MaxFlows
	// attach lists the attachment points. Each needs one program, tried in order until one loads
	// and attaches.
	attach [][]hook
	// enabled reports whether the feature should be loaded. Nil means always.
	enabled func(Options) bool
	// configure sets the object's constants before loading. Optional.
	configure func(*ebpf.CollectionSpec, Options) error
}

func allFeatures() []feature {
	return []feature{
		{
			name:     FeatureRetransmits,
			spec:     loadRetransmit,
			flowMaps: []string{"retransmits"},
			attach: [][]hook{{
				{program: "handle_retransmit", target: "tcp:tcp_retransmit_skb", attachType: "tp_btf"},
				{program: "handle_retransmit_fentry", target: "tcp_retransmit_skb", attachType: "fentry"},
				{program: "handle_retransmit_raw", target: "tcp:tcp_retransmit_skb", attachType: "raw_tp"},
			}},
		},
		{
			name:     FeatureConnections,
			spec:     loadConnect,
			flowMaps: []string{"connect_start", "connect_latency", "connections"},
			attach: [][]hook{{
				{program: "handle_set_state", target: "sock:inet_sock_set_state", attachType: "tp_btf"},
				{program: "handle_set_state_fentry", target: "tcp_set_state", attachType: "fentry"},
				{program: "handle_set_state_raw", target: "sock:inet_sock_set_state", attachType: "raw_tp"},
			}},
		},
		{
			name:     FeatureRTT,
			spec:     loadRtt,
			flowMaps: []string{"rtt"},
			attach: [][]hook{{
				{program: "handle_tcp_probe", target: "tcp:tcp_probe", attachType: "tp_btf"},
				{program: "handle_rcv_established_fentry", target: "tcp_rcv_established", attachType: "fentry"},
				{program: "handle_tcp_probe_raw", target: "tcp:tcp_probe", attachType: "raw_tp"},
			}},
			enabled: func(o Options) bool { return o.RTTSampleRate > 0 },
			configure: func(spec *ebpf.CollectionSpec, o Options) error {
				return setVariable(spec, "rtt_sample_rate", o.RTTSampleRate)
			},
		},
		{
			name:     FeatureResets,
			spec:     loadReset,
			flowMaps: []string{"resets"},
			attach: [][]hook{
				{
					{program: "handle_send_reset", target: "tcp:tcp_send_reset", attachType: "tp_btf"},
					{program: "handle_send_reset_fentry", target: "tcp_send_active_reset", attachType: "fentry"},
					{program: "handle_send_reset_raw", target: "tcp:tcp_send_reset", attachType: "raw_tp"},
				},
				{
					{program: "handle_receive_reset", target: "tcp:tcp_receive_reset", attachType: "tp_btf"},
					{program: "handle_receive_reset_fentry", target: "tcp_reset", attachType: "fentry"},
					{program: "handle_receive_reset_raw", target: "tcp:tcp_receive_reset", attachType: "raw_tp"},
				},
			},
		},
		{
			// tp_btf only: the reason argument needs Linux 5.17, and the function behind the
			// tracepoint was renamed in 6.11. Older kernels reject the program and the feature
			// is disabled.
			name:     FeatureDrops,
			spec:     loadDrop,
			flowMaps: []string{"drops"},
			attach: [][]hook{{
				{program: "handle_kfree_skb", target: "skb:kfree_skb", attachType: "tp_btf"},
			}},
		},
		{
			name:     FeatureDNS,
			spec:     loadDns,
			flowMaps: []string{"dns_latency", "dns_timeouts"},
			attach: [][]hook{
				{
					{program: "handle_dns_egress", target: "net:net_dev_queue", attachType: "tp_btf"},
					{program: "handle_dns_egress_raw", target: "net:net_dev_queue", attachType: "raw_tp"},
				},
				{
					{program: "handle_dns_ingress", target: "net:netif_receive_skb", attachType: "tp_btf"},
					{program: "handle_dns_ingress_raw", target: "net:netif_receive_skb", attachType: "raw_tp"},
				},
			},
			enabled: func(o Options) bool { return o.DNS },
		},
	}
}

// setVariable sets a const volatile global of the object before it is loaded.
func setVariable(spec *ebpf.CollectionSpec, name string, value any) error {
	v, ok := spec.Variables[name]
	if !ok {
		return fmt.Errorf("variable %q missing from object", name)
	}
	if err := v.Set(value); err != nil {
		return fmt.Errorf("set %s: %w", name, err)
	}
	return nil
}

// Programs holds the loaded eBPF objects and their kernel attachments.
type Programs struct {
	maps     map[string]*ebpf.Map // every map of every loaded feature, by name
	progs    []*ebpf.Program
	links    []link.Link
	info     []ProgramInfo
	failures []FeatureError
}

// forceLegacyProbeRead makes raw_tp programs use bpf_probe_read even where
// bpf_probe_read_kernel exists, so tests exercise the path older kernels take.
var forceLegacyProbeRead bool

// builtinBTFPath is where a kernel built with CONFIG_DEBUG_INFO_BTF exposes its BTF.
const builtinBTFPath = "/sys/kernel/btf/vmlinux"

// loadEnv is what every program load of one Load shares.
type loadEnv struct {
	opts Options
	// types describes the kernel for CO-RE relocations; nil uses the kernel's own BTF.
	types *btf.Spec
	// builtinBTF reports whether the kernel has BTF of its own, which tp_btf and fentry need.
	builtinBTF bool
	// tracing reports whether tp_btf and fentry can be used: the kernel has BTF of its own and
	// runs BPF tracing programs (Linux 5.5+). Linux 5.4 can have BTF but only runs raw_tp.
	tracing bool
	// legacyProbeRead replaces bpf_probe_read_kernel (Linux 5.5+) by bpf_probe_read in raw_tp
	// programs.
	legacyProbeRead bool
}

// allows reports whether a hook of attachType may be tried.
func (e loadEnv) allows(attachType string) bool {
	if !e.opts.AttachMode.allows(attachType) {
		return false
	}
	return e.tracing || attachType == "raw_tp"
}

// Load checks kernel support, then loads and attaches every feature it can. A feature that
// fails is reported by Failures; Load only fails if no feature works. Call Close to detach.
func Load(opts Options) (_ *Programs, err error) {
	opts = opts.withDefaults()
	env := loadEnv{opts: opts}

	// tp_btf and fentry need BTF loaded into the kernel. CO-RE relocations only need a
	// description of the kernel's types: a BTF file, or a vmlinux with debug info that
	// btf.LoadKernelSpec finds in /boot or /lib/modules.
	_, err = os.Stat(builtinBTFPath)
	env.builtinBTF = err == nil
	switch {
	case opts.KernelBTF != "":
		path, err := kernelBTFFile(opts.KernelBTF)
		if err != nil {
			return nil, err
		}
		if env.types, err = btf.LoadSpec(path); err != nil {
			return nil, fmt.Errorf("load kernel BTF %s: %w", path, err)
		}
	case !env.builtinBTF:
		if _, err := btf.LoadKernelSpec(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoBTF, err)
		}
	}
	// Kernels before 5.11 account BPF memory against RLIMIT_MEMLOCK.
	if err := rlimit.RemoveMemlock(); err != nil {
		return nil, fmt.Errorf("remove memlock limit: %w", err)
	}
	// Auto mode only needs raw_tp; tp_btf and fentry are used where the kernel runs them.
	env.tracing = env.builtinBTF && features.HaveProgramType(ebpf.Tracing) == nil
	progType := ebpf.RawTracepoint
	if opts.AttachMode == AttachTPBTF || opts.AttachMode == AttachFentry {
		progType = ebpf.Tracing
	}
	if err := features.HaveProgramType(progType); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoTracing, err)
	}
	env.legacyProbeRead = forceLegacyProbeRead ||
		features.HaveProgramHelper(ebpf.RawTracepoint, asm.FnProbeReadKernel) != nil

	p := &Programs{maps: map[string]*ebpf.Map{}}
	defer func() {
		if err != nil {
			_ = p.Close()
		}
	}()

	for _, f := range allFeatures() {
		if f.enabled != nil && !f.enabled(opts) {
			continue
		}
		if err := p.loadFeature(f, env); err != nil {
			p.failures = append(p.failures, FeatureError{Feature: f.name, Err: err})
		}
	}
	if len(p.info) == 0 {
		errs := make([]error, 0, len(p.failures)+1)
		errs = append(errs, ErrNoFeatures)
		for _, f := range p.failures {
			errs = append(errs, f)
		}
		return nil, errors.Join(errs...)
	}
	return p, nil
}

// loadFeature creates the feature's maps, then loads and attaches one program per attachment
// point. On failure everything it created is released.
func (p *Programs) loadFeature(f feature, env loadEnv) (err error) {
	opts := env.opts
	spec, err := f.spec()
	if err != nil {
		return fmt.Errorf("parse object: %w", err)
	}
	for _, name := range f.flowMaps {
		m, ok := spec.Maps[name]
		if !ok {
			return fmt.Errorf("map %q missing from object", name)
		}
		m.MaxEntries = opts.MaxFlows
	}
	if f.configure != nil {
		if err := f.configure(spec, opts); err != nil {
			return err
		}
	}

	// Maps first, without programs, so every program candidate shares them.
	mapsOnly := spec.Copy()
	mapsOnly.Programs = nil
	coll, err := ebpf.NewCollectionWithOptions(mapsOnly, ebpf.CollectionOptions{
		Programs: ebpf.ProgramOptions{KernelTypes: env.types},
	})
	if err != nil {
		return fmt.Errorf("create maps: %w", err)
	}

	var (
		progs []*ebpf.Program
		links []link.Link
		info  []ProgramInfo
	)
	defer func() {
		if err != nil {
			for _, l := range links {
				_ = l.Close()
			}
			for _, prog := range progs {
				_ = prog.Close()
			}
			coll.Close()
		}
	}()

	for _, candidates := range f.attach {
		prog, l, h, err := attachFirst(spec, coll.Maps, candidates, env)
		if err != nil {
			return err
		}
		progs = append(progs, prog)
		links = append(links, l)
		info = append(info, ProgramInfo{Program: h.program, Hook: h.target, AttachType: h.attachType})
	}

	for name, m := range coll.Maps {
		p.maps[name] = m
	}
	p.progs = append(p.progs, progs...)
	p.links = append(p.links, links...)
	p.info = append(p.info, info...)
	return nil
}

// attachFirst loads and attaches the first allowed candidate that works.
func attachFirst(spec *ebpf.CollectionSpec, maps map[string]*ebpf.Map, candidates []hook, env loadEnv) (*ebpf.Program, link.Link, hook, error) {
	errs := make([]error, 0, len(candidates))
	for _, h := range candidates {
		if !env.allows(h.attachType) {
			continue
		}
		prog, err := loadProgram(spec, maps, h.program, env)
		if err != nil {
			errs = append(errs, fmt.Errorf("load %s (%s %s): %w", h.program, h.attachType, h.target, err))
			continue
		}
		var l link.Link
		if h.attachType == "raw_tp" {
			// Raw tracepoints are named without their category.
			_, name, _ := strings.Cut(h.target, ":")
			l, err = link.AttachRawTracepoint(link.RawTracepointOptions{Name: name, Program: prog})
		} else {
			l, err = link.AttachTracing(link.TracingOptions{Program: prog})
		}
		if err != nil {
			_ = prog.Close()
			if h.attachType == "fentry" && errors.Is(err, ebpf.ErrNotSupported) {
				err = fmt.Errorf("%w (fentry needs BPF trampolines: CONFIG_DYNAMIC_FTRACE_WITH_DIRECT_CALLS, "+
					"and Linux 6.0+ on arm64)", err)
			}
			errs = append(errs, fmt.Errorf("attach %s (%s %s): %w", h.program, h.attachType, h.target, err))
			continue
		}
		return prog, l, h, nil
	}
	if len(errs) == 0 {
		if !env.tracing {
			return nil, nil, hook{}, errors.New("no raw_tp hook available (tp_btf and fentry need BTF " +
				"built into the kernel and Linux 5.5+)")
		}
		return nil, nil, hook{}, fmt.Errorf("no %s hook available", env.opts.AttachMode)
	}
	return nil, nil, hook{}, errors.Join(errs...)
}

// loadProgram loads one program of spec, wired to the already created maps.
func loadProgram(spec *ebpf.CollectionSpec, maps map[string]*ebpf.Map, name string, env loadEnv) (*ebpf.Program, error) {
	ps, ok := spec.Programs[name]
	if !ok {
		return nil, fmt.Errorf("program %q missing from object", name)
	}
	ps = ps.Copy()
	if env.legacyProbeRead && ps.Type == ebpf.RawTracepoint {
		useLegacyProbeRead(ps.Instructions)
	}
	one := spec.Copy()
	one.Programs = map[string]*ebpf.ProgramSpec{name: ps}
	coll, err := ebpf.NewCollectionWithOptions(one, ebpf.CollectionOptions{
		MapReplacements: maps,
		Programs:        ebpf.ProgramOptions{KernelTypes: env.types},
	})
	if err != nil {
		return nil, verifierDetail(err)
	}
	defer coll.Close()
	prog := coll.DetachProgram(name)
	if prog == nil {
		return nil, fmt.Errorf("program %q not created", name)
	}
	return prog, nil
}

// useLegacyProbeRead replaces calls to bpf_probe_read_kernel, which Linux 5.5 added and the
// CO-RE read macros use, by bpf_probe_read, which takes the same arguments. On x86 and arm64,
// the architectures tcplens is built for, it reads kernel memory the same way.
func useLegacyProbeRead(insns asm.Instructions) {
	for i := range insns {
		if insns[i].IsBuiltinCall() && insns[i].Constant == int64(asm.FnProbeReadKernel) {
			insns[i].Constant = int64(asm.FnProbeRead)
		}
	}
}

// kernelBTFFile resolves Options.KernelBTF: a file, or a directory holding
// <kernel release>.btf.
func kernelBTFFile(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("kernel BTF: %w", err)
	}
	if !fi.IsDir() {
		return path, nil
	}
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return "", fmt.Errorf("uname: %w", err)
	}
	release := unix.ByteSliceToString(uts.Release[:])
	file := filepath.Join(path, release+".btf")
	if _, err := os.Stat(file); err != nil {
		return "", fmt.Errorf("kernel BTF: no %s.btf in %s for this kernel: %w", release, path, err)
	}
	return file, nil
}

// Info describes the attached programs.
func (p *Programs) Info() []ProgramInfo {
	return append([]ProgramInfo(nil), p.info...)
}

// Failures lists the features that could not be loaded.
func (p *Programs) Failures() []FeatureError {
	return append([]FeatureError(nil), p.failures...)
}

// Retransmits returns the retransmit counter of every flow; Key.Tag is the TCP state.
func (p *Programs) Retransmits() ([]flow.Count, error) { return p.counts("retransmits") }

// Connections returns opened and closed connection counters; Key.Tag is a flow.ConnEvent.
func (p *Programs) Connections() ([]flow.Count, error) { return p.counts("connections") }

// ConnectLatency returns connect latency histograms; Key.Tag is a flow.ConnectResult.
func (p *Programs) ConnectLatency() ([]flow.HistCount, error) { return p.hists("connect_latency") }

// Resets returns reset counters; Key.Tag is a flow.ResetDirection.
func (p *Programs) Resets() ([]flow.Count, error) { return p.counts("resets") }

// Drops returns dropped packet counters; Key.Tag is the kernel drop reason (see DropReasons).
func (p *Programs) Drops() ([]flow.Count, error) { return p.counts("drops") }

// DNS returns DNS request latency histograms; Key.Tag is the DNS response code and the
// remote port is 53.
func (p *Programs) DNS() ([]flow.HistCount, error) { return p.hists("dns_latency") }

// DNSTimeouts moves DNS requests older than DNSTimeout from the pending map to the timeout
// counters, then returns those counters.
func (p *Programs) DNSTimeouts() ([]flow.Count, error) {
	if p.maps["dns_pending"] == nil {
		return nil, nil
	}
	if err := p.expireDNS(monotonicNow() - uint64(DNSTimeout)); err != nil {
		return nil, err
	}
	return p.counts("dns_timeouts")
}

// expireDNS counts and removes pending DNS requests started before cutoff (CLOCK_MONOTONIC
// nanoseconds). Only user space writes dns_timeouts, so adding to CPU 0's value is safe.
func (p *Programs) expireDNS(cutoff uint64) error {
	pending, timeouts := p.maps["dns_pending"], p.maps["dns_timeouts"]
	var (
		key     dnsDnsQuery
		req     dnsDnsRequest
		expired []dnsDnsQuery
		flows   []dnsFlowKey
	)
	iter := pending.Iterate()
	for iter.Next(&key, &req) {
		if req.StartNs < cutoff {
			expired = append(expired, key)
			flows = append(flows, req.Flow)
		}
	}
	if err := iter.Err(); err != nil && !errors.Is(err, ebpf.ErrIterationAborted) {
		return fmt.Errorf("iterate dns_pending map: %w", err)
	}
	for i, k := range expired {
		// A response may have ended the request since it was read.
		if err := pending.Delete(&k); err != nil {
			continue
		}
		var values []uint64
		if err := timeouts.Lookup(&flows[i], &values); err != nil {
			values = make([]uint64, ebpf.MustPossibleCPU())
		}
		values[0]++
		if err := timeouts.Put(&flows[i], values); err != nil {
			return fmt.Errorf("update dns_timeouts map: %w", err)
		}
	}
	return nil
}

// monotonicNow is CLOCK_MONOTONIC in nanoseconds, the clock of bpf_ktime_get_ns.
func monotonicNow() uint64 {
	var ts unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	return uint64(ts.Nano())
}

// RTT returns smoothed RTT histograms of established flows.
func (p *Programs) RTT() ([]flow.HistCount, error) { return p.hists("rtt") }

// counts reads a per-CPU counter map. A map of a feature that is not loaded reads as empty.
func (p *Programs) counts(name string) ([]flow.Count, error) {
	m := p.maps[name]
	if m == nil {
		return nil, nil
	}
	return iterate(name, m, func(key rawFlowKey, values []uint64) (flow.Count, bool) {
		k, ok := decodeKey(key)
		return flow.Count{Key: k, Value: sumPerCPU(values)}, ok
	})
}

// hists reads a per-CPU histogram map. A map of a feature that is not loaded reads as empty.
func (p *Programs) hists(name string) ([]flow.HistCount, error) {
	m := p.maps[name]
	if m == nil {
		return nil, nil
	}
	return iterate(name, m, func(key rawFlowKey, values []hist.Hist) (flow.HistCount, bool) {
		k, ok := decodeKey(key)
		return flow.HistCount{Key: k, Value: sumHists(values)}, ok
	})
}

// iterateAttempts bounds how often a map walk is restarted after the kernel aborted it.
const iterateAttempts = 3

// iterate reads every entry of a per-CPU map. The kernel aborts a walk when entries it has
// not reached yet are deleted under it (LRU evictions on a busy host); the walk then starts
// over, since a partial read would undercount.
func iterate[V, T any](name string, m *ebpf.Map, conv func(rawFlowKey, []V) (T, bool)) ([]T, error) {
	var err error
	for range iterateAttempts {
		var (
			key    rawFlowKey
			values []V
			out    []T
		)
		iter := m.Iterate()
		for iter.Next(&key, &values) {
			if v, ok := conv(key, values); ok {
				out = append(out, v)
			}
		}
		if err = iter.Err(); err == nil {
			return out, nil
		}
		if !errors.Is(err, ebpf.ErrIterationAborted) {
			break
		}
	}
	return nil, fmt.Errorf("iterate %s map: %w", name, err)
}

// Close detaches all programs and frees their maps.
func (p *Programs) Close() error {
	errs := make([]error, 0, len(p.links)+len(p.progs)+len(p.maps))
	for _, l := range p.links {
		errs = append(errs, l.Close())
	}
	for _, prog := range p.progs {
		errs = append(errs, prog.Close())
	}
	for _, m := range p.maps {
		errs = append(errs, m.Close())
	}
	p.links, p.progs, p.maps = nil, nil, nil
	return errors.Join(errs...)
}

func (o Options) withDefaults() Options {
	if o.MaxFlows == 0 {
		o.MaxFlows = DefaultMaxFlows
	}
	// RTTSampleRate 0 means disabled, so it has no default here; config sets one.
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
