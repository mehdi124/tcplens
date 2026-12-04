// Package collector periodically reads kernel counters, turns them into deltas and hands them to
// a Sink (the Prometheus exporter). It depends only on small interfaces, so it is fully unit
// tested without a kernel.
package collector

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mehdi124/tcplens/internal/flow"
)

// DefaultInterval is how often kernel maps are read.
const DefaultInterval = 5 * time.Second

// Source reads cumulative per-flow counters from the kernel.
type Source interface {
	Retransmits() ([]flow.Count, error)
}

// RetransmitLabels are the labels of tcplens_tcp_retransmits_total in standalone mode.
type RetransmitLabels struct {
	LocalAddr  string
	RemoteAddr string
	Port       uint16
	Role       flow.Role
	State      string
}

// Sink receives counter deltas and collection results.
type Sink interface {
	AddRetransmits(labels RetransmitLabels, delta uint64)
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

// Collector turns cumulative kernel counters into deltas.
type Collector struct {
	src  Source
	sink Sink
	cfg  Config
	now  func() time.Time

	mu    sync.Mutex
	prev  map[flow.Key]uint64
	ready atomic.Bool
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
	return &Collector{src: src, sink: sink, cfg: cfg, now: time.Now, prev: map[flow.Key]uint64{}}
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

// Collect reads the kernel counters once and emits the change since the previous call.
//
// Kernel counters only grow while a flow stays in its LRU map. If a flow is evicted and later
// re-added its counter restarts; a value lower than the previous one is treated as a restart and
// reported in full.
func (c *Collector) Collect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	start := c.now()
	counts, err := c.src.Retransmits()
	if err != nil {
		c.sink.ObserveCollect(c.now().Sub(start), err)
		return err
	}

	seen := make(map[flow.Key]uint64, len(counts))
	deltas := make(map[RetransmitLabels]uint64)
	for _, fc := range counts {
		delta := fc.Value
		if prev, ok := c.prev[fc.Key]; ok && fc.Value >= prev {
			delta = fc.Value - prev
		}
		seen[fc.Key] = fc.Value
		if delta > 0 {
			deltas[c.labels(fc.Key)] += delta
		}
	}
	// Flows that disappeared from the map were evicted; forgetting them bounds memory.
	c.prev = seen

	for l, d := range deltas {
		c.sink.AddRetransmits(l, d)
	}
	c.sink.ObserveCollect(c.now().Sub(start), nil)
	c.ready.Store(true)
	return nil
}

func (c *Collector) labels(k flow.Key) RetransmitLabels {
	port, role := c.cfg.Ports.Classify(k.LocalPort, k.RemotePort)
	return RetransmitLabels{
		LocalAddr:  k.Local.String(),
		RemoteAddr: k.Remote.String(),
		Port:       port,
		Role:       role,
		State:      k.State.String(),
	}
}
