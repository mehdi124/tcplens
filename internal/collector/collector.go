// Package collector periodically reads kernel counters, turns them into deltas and hands them to
// a Sink (the Prometheus exporter). It depends only on small interfaces, so it is fully unit
// tested without a kernel.
package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mehdi124/tcplens/internal/cardinality"
	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

// Defaults.
const (
	// DefaultInterval is how often kernel maps are read.
	DefaultInterval = 5 * time.Second
	// DefaultMaxPeers is how many peers each local side is labeled with.
	DefaultMaxPeers = 50
	// DefaultIdleTimeout is how long a series or a peer slot is kept without traffic.
	DefaultIdleTimeout = 15 * time.Minute
)

// Other is the label value of peers beyond the per-source peer limit.
const Other = "other"

// Source reads cumulative per-flow values from the kernel. A feature that is not loaded
// returns nil.
type Source interface {
	// Retransmits returns counters whose Key.Tag is the TCP state.
	Retransmits() ([]flow.Count, error)
	// Connections returns counters whose Key.Tag is a flow.ConnEvent.
	Connections() ([]flow.Count, error)
	// ConnectLatency returns histograms whose Key.Tag is a flow.ConnectResult.
	ConnectLatency() ([]flow.HistCount, error)
	// RTT returns smoothed RTT histograms of established flows.
	RTT() ([]flow.HistCount, error)
	// Resets returns counters whose Key.Tag is a flow.ResetDirection.
	Resets() ([]flow.Count, error)
	// Drops returns counters of dropped packets whose Key.Tag is a kernel drop reason. Both
	// ports are 0.
	Drops() ([]flow.Count, error)
	// DNS returns DNS request latency histograms whose Key.Tag is the response code.
	DNS() ([]flow.HistCount, error)
	// DNSTimeouts returns counters of DNS requests that got no response.
	DNSTimeouts() ([]flow.Count, error)
}

// Side is one end of a flow as label values. Standalone mode only uses Addr; Kubernetes mode
// uses the other fields. Unused fields stay empty.
type Side struct {
	Addr      string
	Namespace string
	Pod       string
	Workload  string
	Kind      string
}

// Labels identify one series of a flow metric.
type Labels struct {
	Local  Side
	Remote Side
	// Port is the service port: the remote port when the local side is the client, the local
	// port when it is the server.
	Port uint16
	Role flow.Role
	// Detail is the metric-specific label: the TCP state of a retransmit, the result of a
	// connect, the direction of a reset or the reason of a drop. It is empty for the other
	// metrics.
	Detail string
}

// Resolver names the two ends of a flow.
type Resolver interface {
	Local(k flow.Key) Side
	Remote(k flow.Key) Side
	// Other is the remote side of peers beyond the peer limit.
	Other() Side
}

// AddrResolver names both ends of a flow by IP address. It is the resolver of standalone mode.
type AddrResolver struct{}

// Local implements Resolver.
func (AddrResolver) Local(k flow.Key) Side { return Side{Addr: k.Local.String()} }

// Remote implements Resolver.
func (AddrResolver) Remote(k flow.Key) Side { return Side{Addr: k.Remote.String()} }

// Other implements Resolver.
func (AddrResolver) Other() Side { return Side{Addr: Other} }

// Sink receives deltas and collection results.
type Sink interface {
	AddRetransmits(labels Labels, delta uint64)
	AddConnectionsOpened(labels Labels, delta uint64)
	AddConnectionsClosed(labels Labels, delta uint64)
	ObserveConnectLatency(labels Labels, delta hist.Hist)
	ObserveRTT(labels Labels, delta hist.Hist)
	AddResets(labels Labels, delta uint64)
	// AddDrops receives labels without Port and Role.
	AddDrops(labels Labels, delta uint64)
	// ObserveDNS and AddDNSTimeouts receive labels without Port and Role; Detail of
	// ObserveDNS is the response code.
	ObserveDNS(labels Labels, delta hist.Hist)
	AddDNSTimeouts(labels Labels, delta uint64)
	ObserveCollect(duration time.Duration, err error)
	// Expire drops series not updated since before.
	Expire(before time.Time)
}

// Config configures a Collector.
type Config struct {
	// Interval between collections. Defaults to DefaultInterval.
	Interval time.Duration
	// Ports classifies flows into service port and role. Defaults to flow.DefaultEphemeralRange.
	Ports flow.EphemeralRange
	// Resolver names the ends of each flow. Defaults to AddrResolver.
	Resolver Resolver
	// MaxPeers is how many remote sides each local side is labeled with; the others become
	// Resolver.Other(). 0 means no limit.
	MaxPeers int
	// IdleTimeout is how long series and peer slots are kept without traffic. Defaults to
	// DefaultIdleTimeout.
	IdleTimeout time.Duration
	// DropReason names the drop reason of a drops counter. Defaults to "reason_<n>".
	DropReason func(tag uint8) string
	// Logger for collection errors. Defaults to slog.Default().
	Logger *slog.Logger
}

// Collector turns cumulative kernel values into deltas.
type Collector struct {
	src  Source
	sink Sink
	cfg  Config
	now  func() time.Time

	mu             sync.Mutex
	peers          *cardinality.Guard[Side]
	collectStart   time.Time
	retransmits    counterDeltas
	connections    counterDeltas
	connectLatency histDeltas
	rtt            histDeltas
	resets         counterDeltas
	drops          counterDeltas
	dns            histDeltas
	dnsTimeouts    counterDeltas
	ready          atomic.Bool
}

// New returns a Collector reading from src and writing to sink.
func New(src Source, sink Sink, cfg Config) *Collector {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Ports == (flow.EphemeralRange{}) {
		cfg.Ports = flow.DefaultEphemeralRange
	}
	if cfg.Resolver == nil {
		cfg.Resolver = AddrResolver{}
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.DropReason == nil {
		cfg.DropReason = func(tag uint8) string { return "reason_" + strconv.Itoa(int(tag)) }
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Collector{src: src, sink: sink, cfg: cfg, now: time.Now, peers: cardinality.New[Side](cfg.MaxPeers)}
}

// Ready reports whether at least one collection has succeeded.
func (c *Collector) Ready() bool { return c.ready.Load() }

// Run collects immediately and then every Interval until ctx is canceled.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.Interval)
	defer ticker.Stop()
	for {
		if err := c.Collect(); err != nil {
			c.cfg.Logger.Warn("collection failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Collect reads every kernel map once and emits the change since the previous call. A map that
// fails to read is skipped; the others are still emitted and the errors are returned joined.
//
// Kernel values only grow while a flow stays in its LRU map. If a flow is evicted and later
// re-added its value restarts; a value lower than the previous one is treated as a restart and
// reported in full.
func (c *Collector) Collect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	start := c.now()
	c.collectStart = start
	var errs []error

	if counts, err := c.src.Retransmits(); err != nil {
		errs = append(errs, fmt.Errorf("retransmits: %w", err))
	} else {
		emitCounts(c.retransmits.update(counts), func(k flow.Key) (Labels, bool) {
			return c.labels(k, flow.State(k.Tag).String()), true
		}, c.sink.AddRetransmits)
	}

	if counts, err := c.src.Connections(); err != nil {
		errs = append(errs, fmt.Errorf("connections: %w", err))
	} else {
		deltas := c.connections.update(counts)
		emitCounts(deltas, c.eventLabels(flow.ConnOpened), c.sink.AddConnectionsOpened)
		emitCounts(deltas, c.eventLabels(flow.ConnClosed), c.sink.AddConnectionsClosed)
	}

	if hists, err := c.src.ConnectLatency(); err != nil {
		errs = append(errs, fmt.Errorf("connect latency: %w", err))
	} else {
		emitHists(c.connectLatency.update(hists), func(k flow.Key) Labels {
			// The local side of a connect() is always the client.
			local, remote := c.sides(k)
			return Labels{
				Local:  local,
				Remote: remote,
				Port:   k.RemotePort,
				Role:   flow.RoleClient,
				Detail: flow.ConnectResult(k.Tag).String(),
			}
		}, c.sink.ObserveConnectLatency)
	}

	if hists, err := c.src.RTT(); err != nil {
		errs = append(errs, fmt.Errorf("rtt: %w", err))
	} else {
		emitHists(c.rtt.update(hists), func(k flow.Key) Labels { return c.labels(k, "") }, c.sink.ObserveRTT)
	}

	if counts, err := c.src.Resets(); err != nil {
		errs = append(errs, fmt.Errorf("resets: %w", err))
	} else {
		emitCounts(c.resets.update(counts), func(k flow.Key) (Labels, bool) {
			return c.labels(k, flow.ResetDirection(k.Tag).String()), true
		}, c.sink.AddResets)
	}

	if counts, err := c.src.Drops(); err != nil {
		errs = append(errs, fmt.Errorf("drops: %w", err))
	} else {
		emitCounts(c.drops.update(counts), func(k flow.Key) (Labels, bool) {
			local, remote := c.sides(k)
			return Labels{Local: local, Remote: remote, Detail: c.cfg.DropReason(k.Tag)}, true
		}, c.sink.AddDrops)
	}

	if hists, err := c.src.DNS(); err != nil {
		errs = append(errs, fmt.Errorf("dns: %w", err))
	} else {
		emitHists(c.dns.update(hists), func(k flow.Key) Labels {
			local, remote := c.sides(k)
			return Labels{Local: local, Remote: remote, Detail: DNSResponseCode(k.Tag)}
		}, c.sink.ObserveDNS)
	}

	if counts, err := c.src.DNSTimeouts(); err != nil {
		errs = append(errs, fmt.Errorf("dns timeouts: %w", err))
	} else {
		emitCounts(c.dnsTimeouts.update(counts), func(k flow.Key) (Labels, bool) {
			local, remote := c.sides(k)
			return Labels{Local: local, Remote: remote}, true
		}, c.sink.AddDNSTimeouts)
	}

	idleSince := start.Add(-c.cfg.IdleTimeout)
	c.peers.Expire(idleSince)
	c.sink.Expire(idleSince)

	err := errors.Join(errs...)
	c.sink.ObserveCollect(c.now().Sub(start), err)
	if err == nil {
		c.ready.Store(true)
	}
	return err
}

// dnsResponseCodes names the DNS response codes (RFC 1035, RFC 2136) a resolver commonly
// returns.
var dnsResponseCodes = map[uint8]string{
	0: "noerror", 1: "formerr", 2: "servfail", 3: "nxdomain", 4: "notimp", 5: "refused",
	6: "yxdomain", 7: "yxrrset", 8: "nxrrset", 9: "notauth", 10: "notzone",
}

// DNSResponseCode names a DNS response code: noerror, nxdomain, servfail, ... or rcode_<n>.
func DNSResponseCode(rcode uint8) string {
	if name, ok := dnsResponseCodes[rcode]; ok {
		return name
	}
	return "rcode_" + strconv.Itoa(int(rcode))
}

// labels names a flow with its service port and role.
func (c *Collector) labels(k flow.Key, detail string) Labels {
	port, role := c.cfg.Ports.Classify(k.LocalPort, k.RemotePort)
	local, remote := c.sides(k)
	return Labels{
		Local:  local,
		Remote: remote,
		Port:   port,
		Role:   role,
		Detail: detail,
	}
}

// sides names both ends of a flow, replacing the remote side by Other when the local side
// already has MaxPeers other peers.
func (c *Collector) sides(k flow.Key) (local, remote Side) {
	local, remote = c.cfg.Resolver.Local(k), c.cfg.Resolver.Remote(k)
	if !c.peers.Allow(local, remote, c.collectStart) {
		remote = c.cfg.Resolver.Other()
	}
	return local, remote
}

// eventLabels selects the connection counters of one event.
func (c *Collector) eventLabels(ev flow.ConnEvent) func(flow.Key) (Labels, bool) {
	return func(k flow.Key) (Labels, bool) {
		if flow.ConnEvent(k.Tag) != ev {
			return Labels{}, false
		}
		return c.labels(k, ""), true
	}
}

// emitCounts adds up the deltas of flows that share labels and hands each sum to add. Flows for
// which label returns false are skipped.
func emitCounts(deltas []flow.Count, label func(flow.Key) (Labels, bool), add func(Labels, uint64)) {
	sums := map[Labels]uint64{}
	for _, d := range deltas {
		if l, ok := label(d.Key); ok {
			sums[l] += d.Value
		}
	}
	for l, v := range sums {
		add(l, v)
	}
}

// emitHists merges the histogram deltas of flows that share labels and hands each to observe.
func emitHists(deltas []flow.HistCount, label func(flow.Key) Labels, observe func(Labels, hist.Hist)) {
	sums := map[Labels]hist.Hist{}
	for _, d := range deltas {
		l := label(d.Key)
		h := sums[l]
		h.Add(d.Value)
		sums[l] = h
	}
	for l, h := range sums {
		observe(l, h)
	}
}

// counterDeltas remembers the last value of every flow of one counter map.
type counterDeltas struct{ prev map[flow.Key]uint64 }

// update returns the non-zero change of every flow since the last call. Flows missing from
// counts were evicted and are forgotten, which bounds memory.
func (t *counterDeltas) update(counts []flow.Count) []flow.Count {
	seen := make(map[flow.Key]uint64, len(counts))
	var out []flow.Count
	for _, fc := range counts {
		delta := fc.Value
		if prev, ok := t.prev[fc.Key]; ok && fc.Value >= prev {
			delta = fc.Value - prev
		}
		seen[fc.Key] = fc.Value
		if delta > 0 {
			out = append(out, flow.Count{Key: fc.Key, Value: delta})
		}
	}
	t.prev = seen
	return out
}

// histDeltas remembers the last histogram of every flow of one histogram map.
type histDeltas struct{ prev map[flow.Key]hist.Hist }

// update returns the non-empty change of every flow since the last call.
func (t *histDeltas) update(hists []flow.HistCount) []flow.HistCount {
	seen := make(map[flow.Key]hist.Hist, len(hists))
	var out []flow.HistCount
	for _, fh := range hists {
		delta := fh.Value
		if prev, ok := t.prev[fh.Key]; ok {
			if d, ok := fh.Value.Sub(prev); ok {
				delta = d
			}
		}
		seen[fh.Key] = fh.Value
		if !delta.IsZero() {
			out = append(out, flow.HistCount{Key: fh.Key, Value: delta})
		}
	}
	t.prev = seen
	return out
}
