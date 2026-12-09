// Package metrics defines every Prometheus metric tcplens exports. It is the single source of
// truth for metric names, help texts and labels.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/hist"
	"github.com/mehdi124/tcplens/internal/version"
)

const prefix = "tcplens"

// Program describes one attached eBPF program.
type Program struct {
	Name       string
	Hook       string
	AttachType string
}

// Metrics owns the Prometheus registry and all tcplens metrics.
type Metrics struct {
	registry        *prometheus.Registry
	retransmits     *flowVec[uint64]
	opened          *flowVec[uint64]
	closed          *flowVec[uint64]
	connectDuration *flowVec[hist.Hist]
	rtt             *flowVec[hist.Hist]
	resets          *flowVec[uint64]
	drops           *flowVec[uint64]
	dnsDuration     *flowVec[hist.Hist]
	dnsTimeouts     *flowVec[uint64]
	collectErrors   prometheus.Counter
	collectDuration prometheus.Histogram
	programInfo     *prometheus.GaugeVec
}

// New creates the registry, registers all metrics and records build information. The schema
// selects the labels of flow metrics.
func New(info version.Info, kernel string, schema Schema) *Metrics {
	side := "local and remote address"
	if schema.name == Kubernetes.name {
		side = "local pod and remote workload"
	}
	flow := flowLabels{schema: schema, role: true}
	name := func(n string) string { return prometheus.BuildFQName(prefix, "tcp", n) }
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		retransmits: newCounterVec(name("retransmits_total"),
			"TCP segments retransmitted, by "+side+", service port, local role and TCP state.",
			flowLabels{schema: schema, role: true, detail: "state"}),
		opened: newCounterVec(name("connections_opened_total"),
			"TCP connections that completed the handshake, by "+side+", service port and local role.", flow),
		closed: newCounterVec(name("connections_closed_total"),
			"Established TCP connections that ended, by "+side+", service port and local role.", flow),
		connectDuration: newHistVec(name("connect_duration_seconds"),
			"Time from connect() to the end of the TCP handshake, by "+side+", remote port and result.",
			flowLabels{schema: schema, detail: "result"}),
		resets: newCounterVec(name("resets_total"),
			"TCP resets sent or received, by "+side+", service port, local role and direction.",
			flowLabels{schema: schema, role: true, detail: "direction"}),
		drops: newCounterVec(name("drops_total"),
			"TCP packets the kernel dropped, by "+side+" and drop reason.",
			flowLabels{schema: schema, noPort: true, detail: "reason"}),
		dnsDuration: newHistVec(prometheus.BuildFQName(prefix, "dns", "request_duration_seconds"),
			"Time from a DNS query over UDP to its response, by "+side+" (the DNS server) and response code.",
			flowLabels{schema: schema, noPort: true, detail: "rcode"}),
		dnsTimeouts: newCounterVec(prometheus.BuildFQName(prefix, "dns", "timeouts_total"),
			"DNS queries over UDP without a response within 5 seconds, by "+side+" (the DNS server).",
			flowLabels{schema: schema, noPort: true}),
		rtt: newHistVec(name("rtt_seconds"),
			"Smoothed round-trip time of established TCP connections, sampled on received segments, "+
				"by "+side+", service port and local role.", flow),
		collectErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: prefix,
			Subsystem: "agent",
			Name:      "collect_errors_total",
			Help:      "Failed reads of kernel maps.",
		}),
		collectDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: prefix,
			Subsystem: "agent",
			Name:      "collect_duration_seconds",
			Help:      "Time spent reading kernel maps per collection.",
			Buckets:   prometheus.ExponentialBuckets(0.0005, 2, 12), // 0.5ms .. ~1s
		}),
		programInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: prefix,
			Subsystem: "agent",
			Name:      "bpf_program_info",
			Help:      "Attached eBPF programs (value is always 1).",
		}, []string{"program", "hook", "attach_type"}),
	}

	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: prefix,
		Subsystem: "agent",
		Name:      "build_info",
		Help:      "Build and runtime information about the agent (value is always 1).",
	}, []string{"version", "commit", "goversion", "platform", "kernel"})
	buildInfo.WithLabelValues(info.Version, info.Commit, info.GoVersion, info.Platform, kernel).Set(1)

	m.registry.MustRegister(
		m.retransmits, m.opened, m.closed, m.connectDuration, m.rtt, m.resets, m.drops, m.dnsDuration, m.dnsTimeouts, m.collectErrors, m.collectDuration, m.programInfo, buildInfo,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return m
}

// Registry returns the underlying registry.
func (m *Metrics) Registry() *prometheus.Registry { return m.registry }

// Handler serves the metrics in the Prometheus and OpenMetrics text formats.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{EnableOpenMetrics: true})
}

// SetPrograms records the attached eBPF programs.
func (m *Metrics) SetPrograms(programs []Program) {
	m.programInfo.Reset()
	for _, p := range programs {
		m.programInfo.WithLabelValues(p.Name, p.Hook, p.AttachType).Set(1)
	}
}

// AddRetransmits implements collector.Sink.
func (m *Metrics) AddRetransmits(l collector.Labels, delta uint64) { m.retransmits.add(l, delta) }

// AddConnectionsOpened implements collector.Sink.
func (m *Metrics) AddConnectionsOpened(l collector.Labels, delta uint64) { m.opened.add(l, delta) }

// AddConnectionsClosed implements collector.Sink.
func (m *Metrics) AddConnectionsClosed(l collector.Labels, delta uint64) { m.closed.add(l, delta) }

// ObserveConnectLatency implements collector.Sink.
func (m *Metrics) ObserveConnectLatency(l collector.Labels, delta hist.Hist) {
	m.connectDuration.add(l, delta)
}

// AddResets implements collector.Sink.
func (m *Metrics) AddResets(l collector.Labels, delta uint64) { m.resets.add(l, delta) }

// AddDrops implements collector.Sink.
func (m *Metrics) AddDrops(l collector.Labels, delta uint64) { m.drops.add(l, delta) }

// ObserveDNS implements collector.Sink.
func (m *Metrics) ObserveDNS(l collector.Labels, delta hist.Hist) { m.dnsDuration.add(l, delta) }

// AddDNSTimeouts implements collector.Sink.
func (m *Metrics) AddDNSTimeouts(l collector.Labels, delta uint64) { m.dnsTimeouts.add(l, delta) }

// ObserveRTT implements collector.Sink.
func (m *Metrics) ObserveRTT(l collector.Labels, delta hist.Hist) { m.rtt.add(l, delta) }

// Expire implements collector.Sink.
func (m *Metrics) Expire(before time.Time) {
	for _, v := range []interface{ expire(time.Time) }{
		m.retransmits, m.opened, m.closed, m.connectDuration, m.rtt, m.resets, m.drops,
		m.dnsDuration, m.dnsTimeouts,
	} {
		v.expire(before)
	}
}

// ObserveCollect implements collector.Sink.
func (m *Metrics) ObserveCollect(d time.Duration, err error) {
	m.collectDuration.Observe(d.Seconds())
	if err != nil {
		m.collectErrors.Inc()
	}
}

var _ collector.Sink = (*Metrics)(nil)
