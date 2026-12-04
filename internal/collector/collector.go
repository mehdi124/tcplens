// Package collector periodically reads kernel counters, turns them into deltas and hands them to
// a Sink (the Prometheus exporter). It depends only on small interfaces, so it is fully unit
// tested without a kernel.
package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

// DefaultInterval is how often kernel maps are read.
const DefaultInterval = 5 * time.Second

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
}

// FlowLabels identify a flow in standalone mode.
type FlowLabels struct {
	LocalAddr  string
	RemoteAddr string
	Port       uint16
	Role       flow.Role
}

// RetransmitLabels are the labels of tcplens_tcp_retransmits_total.
type RetransmitLabels struct {
	LocalAddr  string
	RemoteAddr string
	Port       uint16
	Role       flow.Role
	State      string
}

// ConnectLabels are the labels of tcplens_tcp_connect_duration_seconds. The local side is
// always the client, so Port is the remote port and there is no role.
type ConnectLabels struct {
	LocalAddr  string
	RemoteAddr string
	Port       uint16
	Result     string
}

// ResetLabels are the labels of tcplens_tcp_resets_total.
type ResetLabels struct {
	LocalAddr  string
	RemoteAddr string
	Port       uint16
	Role       flow.Role
	Direction  string
}

// Sink receives deltas and collection results.
type Sink interface {
	AddRetransmits(labels RetransmitLabels, delta uint64)
	AddConnectionsOpened(labels FlowLabels, delta uint64)
	AddConnectionsClosed(labels FlowLabels, delta uint64)
	ObserveConnectLatency(labels ConnectLabels, delta hist.Hist)
	ObserveRTT(labels FlowLabels, delta hist.Hist)
	AddResets(labels ResetLabels, delta uint64)
	ObserveCollect(duration time.Duration, err error)
}

// Config configures a Collector.
type Config struct {
	// Interval between collections. Defaults to DefaultInterval.
	Interval time.Duration
	// Ports classifies flows into service port and role. Defaults to flow.DefaultEphemeralRange.
	Ports flow.EphemeralRange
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
	retransmits    counterDeltas
	connections    counterDeltas
	connectLatency histDeltas
	rtt            histDeltas
	resets         counterDeltas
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
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Collector{src: src, sink: sink, cfg: cfg, now: time.Now}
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
	var errs []error

	if counts, err := c.src.Retransmits(); err != nil {
		errs = append(errs, fmt.Errorf("retransmits: %w", err))
	} else {
		deltas := map[RetransmitLabels]uint64{}
		for _, d := range c.retransmits.update(counts) {
			fl := c.flowLabels(d.Key)
			l := RetransmitLabels{fl.LocalAddr, fl.RemoteAddr, fl.Port, fl.Role, flow.State(d.Key.Tag).String()}
			deltas[l] += d.Value
		}
		for l, d := range deltas {
			c.sink.AddRetransmits(l, d)
		}
	}

	if counts, err := c.src.Connections(); err != nil {
		errs = append(errs, fmt.Errorf("connections: %w", err))
	} else {
		opened, closed := map[FlowLabels]uint64{}, map[FlowLabels]uint64{}
		for _, d := range c.connections.update(counts) {
			switch flow.ConnEvent(d.Key.Tag) {
			case flow.ConnOpened:
				opened[c.flowLabels(d.Key)] += d.Value
			case flow.ConnClosed:
				closed[c.flowLabels(d.Key)] += d.Value
			}
		}
		for l, d := range opened {
			c.sink.AddConnectionsOpened(l, d)
		}
		for l, d := range closed {
			c.sink.AddConnectionsClosed(l, d)
		}
	}

	if hists, err := c.src.ConnectLatency(); err != nil {
		errs = append(errs, fmt.Errorf("connect latency: %w", err))
	} else {
		deltas := map[ConnectLabels]hist.Hist{}
		for _, d := range c.connectLatency.update(hists) {
			l := ConnectLabels{
				LocalAddr:  d.Key.Local.String(),
				RemoteAddr: d.Key.Remote.String(),
				Port:       d.Key.RemotePort,
				Result:     flow.ConnectResult(d.Key.Tag).String(),
			}
			h := deltas[l]
			h.Add(d.Value)
			deltas[l] = h
		}
		for l, h := range deltas {
			c.sink.ObserveConnectLatency(l, h)
		}
	}

	if hists, err := c.src.RTT(); err != nil {
		errs = append(errs, fmt.Errorf("rtt: %w", err))
	} else {
		deltas := map[FlowLabels]hist.Hist{}
		for _, d := range c.rtt.update(hists) {
			l := c.flowLabels(d.Key)
			h := deltas[l]
			h.Add(d.Value)
			deltas[l] = h
		}
		for l, h := range deltas {
			c.sink.ObserveRTT(l, h)
		}
	}

	if counts, err := c.src.Resets(); err != nil {
		errs = append(errs, fmt.Errorf("resets: %w", err))
	} else {
		deltas := map[ResetLabels]uint64{}
		for _, d := range c.resets.update(counts) {
			fl := c.flowLabels(d.Key)
			l := ResetLabels{fl.LocalAddr, fl.RemoteAddr, fl.Port, fl.Role, flow.ResetDirection(d.Key.Tag).String()}
			deltas[l] += d.Value
		}
		for l, d := range deltas {
			c.sink.AddResets(l, d)
		}
	}

	err := errors.Join(errs...)
	c.sink.ObserveCollect(c.now().Sub(start), err)
	if err == nil {
		c.ready.Store(true)
	}
	return err
}

func (c *Collector) flowLabels(k flow.Key) FlowLabels {
	port, role := c.cfg.Ports.Classify(k.LocalPort, k.RemotePort)
	return FlowLabels{LocalAddr: k.Local.String(), RemoteAddr: k.Remote.String(), Port: port, Role: role}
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
