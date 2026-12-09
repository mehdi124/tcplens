//go:build linux

package bpf

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/rlimit"

	"github.com/mehdi124/tcplens/internal/xdprules"
)

// XDP is the attached packet filter. Its rules can be replaced while it runs.
type XDP struct {
	objs   xdpObjects
	links  []link.Link
	ifaces map[uint32]string // by index

	mu    sync.Mutex
	rules int
}

// LoadXDP loads the filter, with no rules, and attaches it to every interface. Rate limiting
// starts at once; call SetRules to block or exempt sources.
func LoadXDP(opts XDPOptions) (_ *XDP, err error) {
	if len(opts.Interfaces) == 0 {
		return nil, ErrNoXDPInterfaces
	}
	if err := rlimit.RemoveMemlock(); err != nil {
		return nil, fmt.Errorf("remove memlock limit: %w", err)
	}
	spec, err := loadXdp()
	if err != nil {
		return nil, fmt.Errorf("parse object: %w", err)
	}
	if err := setVariable(spec, "rate_limit", opts.RateLimit); err != nil {
		return nil, err
	}
	var dry uint8
	if opts.DryRun {
		dry = 1
	}
	if err := setVariable(spec, "dry_run", dry); err != nil {
		return nil, err
	}

	x := &XDP{ifaces: map[uint32]string{}}
	if err := spec.LoadAndAssign(&x.objs, nil); err != nil {
		return nil, fmt.Errorf("load XDP filter: %w", verifierDetail(err))
	}
	defer func() {
		if err != nil {
			_ = x.Close()
		}
	}()
	for _, name := range opts.Interfaces {
		iface, err := net.InterfaceByName(name)
		if err != nil {
			return nil, fmt.Errorf("XDP interface %q: %w", name, err)
		}
		l, err := link.AttachXDP(link.XDPOptions{Program: x.objs.XdpFilter, Interface: iface.Index})
		if err != nil {
			return nil, fmt.Errorf("attach XDP filter to %s: %w", name, err)
		}
		x.links = append(x.links, l)
		x.ifaces[uint32(iface.Index)] = name
	}
	return x, nil
}

// SetRules replaces the rules: rules not in the new set are removed, the others added or
// updated. Packets see the old or the new action of each prefix, never none of both.
func (x *XDP) SetRules(rules []xdprules.Rule) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	want4 := map[xdpLpmV4]uint8{}
	want6 := map[xdpLpmV6]uint8{}
	for _, r := range rules {
		p := r.Prefix.Masked()
		if p.Addr().Is4() {
			want4[xdpLpmV4{Prefixlen: uint32(p.Bits()), Addr: p.Addr().As4()}] = uint8(r.Action)
		} else {
			want6[xdpLpmV6{Prefixlen: uint32(p.Bits()), Addr: p.Addr().As16()}] = uint8(r.Action)
		}
	}
	if err := syncRules(x.objs.XdpRulesV4, want4); err != nil {
		return fmt.Errorf("IPv4 rules: %w", err)
	}
	if err := syncRules(x.objs.XdpRulesV6, want6); err != nil {
		return fmt.Errorf("IPv6 rules: %w", err)
	}
	x.rules = len(rules)
	return nil
}

// syncRules makes m hold exactly want. New and changed entries are written before stale ones
// are removed.
func syncRules[K comparable](m *ebpf.Map, want map[K]uint8) error {
	var (
		key   K
		value uint8
		stale []K
	)
	iter := m.Iterate()
	for iter.Next(&key, &value) {
		if _, ok := want[key]; !ok {
			stale = append(stale, key)
		}
	}
	if err := iter.Err(); err != nil {
		return err
	}
	for k, v := range want {
		if err := m.Put(&k, &v); err != nil {
			return err
		}
	}
	for _, k := range stale {
		if err := m.Delete(&k); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return err
		}
	}
	return nil
}

// Rules returns how many rules are loaded.
func (x *XDP) Rules() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.rules
}

// Counts returns the packets per interface and verdict since the filter was attached.
func (x *XDP) Counts() ([]XDPCount, error) {
	var (
		key    xdpXdpStatKey
		values []uint64
		out    []XDPCount
	)
	iter := x.objs.XdpStats.Iterate()
	for iter.Next(&key, &values) {
		name, ok := x.ifaces[key.Ifindex]
		if !ok {
			name = "ifindex_" + strconv.FormatUint(uint64(key.Ifindex), 10)
		}
		out = append(out, XDPCount{Interface: name, Verdict: xdpVerdictName(key.Verdict), Packets: sumPerCPU(values)})
	}
	if err := iter.Err(); err != nil {
		return nil, fmt.Errorf("iterate xdp_stats map: %w", err)
	}
	return out, nil
}

func xdpVerdictName(v uint32) string {
	switch xdpXdpVerdict(v) {
	case xdpXdpVerdictVERDICT_BLOCKED:
		return XDPBlocked
	case xdpXdpVerdictVERDICT_RATE_LIMITED:
		return XDPRateLimited
	default:
		return XDPPassed
	}
}

// Close detaches the filter from every interface.
func (x *XDP) Close() error {
	errs := make([]error, 0, len(x.links)+1)
	for _, l := range x.links {
		errs = append(errs, l.Close())
	}
	x.links = nil
	errs = append(errs, x.objs.Close())
	return errors.Join(errs...)
}

// Keep the rule action values in step with the program.
var _ = [1]struct{}{}[uint8(xdpXdpRuleRULE_BLOCK)-uint8(xdprules.Block)]
var _ = [1]struct{}{}[uint8(xdpXdpRuleRULE_ALLOW)-uint8(xdprules.Allow)]
