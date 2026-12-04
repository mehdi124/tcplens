// Package metrics defines every Prometheus metric tcplens exports. It is the single source of
// truth for metric names, help texts and labels.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/hist"
	"github.com/mehdi124/tcplens/internal/version"
)

const namespace = "tcplens"

var flowLabelNames = []string{"local_addr", "remote_addr", "port", "role"}

// Program describes one attached eBPF program.
type Program struct {
	Name       string
	Hook       string
	AttachType string
}

// Metrics owns the Prometheus registry and all tcplens metrics.
type Metrics struct {
	registry        *prometheus.Registry
	retransmits     *prometheus.CounterVec
	opened          *prometheus.CounterVec
	closed          *prometheus.CounterVec
	connectDuration *histVec
	rtt             *histVec
	resets          *prometheus.CounterVec
	collectErrors   prometheus.Counter
	collectDuration prometheus.Histogram
	programInfo     *prometheus.GaugeVec
}

// New creates the registry, registers all metrics and records build information.
func New(info version.Info, kernel string) *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		retransmits: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: "tcp",
			Name:      "retransmits_total",
			Help:      "TCP segments retransmitted, by local and remote address, service port, local role and TCP state.",
		}, []string{"local_addr", "remote_addr", "port", "role", "state"}),
		opened: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: "tcp",
			Name:      "connections_opened_total",
			Help:      "TCP connections that completed the handshake, by local and remote address, service port and local role.",
		}, flowLabelNames),
		closed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: "tcp",
			Name:      "connections_closed_total",
			Help:      "Established TCP connections that ended, by local and remote address, service port and local role.",
		}, flowLabelNames),
		connectDuration: newHistVec(
			prometheus.BuildFQName(namespace, "tcp", "connect_duration_seconds"),
			"Time from connect() to the end of the TCP handshake, by local and remote address, remote port and result.",
			[]string{"local_addr", "remote_addr", "port", "result"},
		),
		resets: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: "tcp",
			Name:      "resets_total",
			Help:      "TCP resets sent or received, by local and remote address, service port, local role and direction.",
		}, []string{"local_addr", "remote_addr", "port", "role", "direction"}),
		rtt: newHistVec(
			prometheus.BuildFQName(namespace, "tcp", "rtt_seconds"),
			"Smoothed round-trip time of established TCP connections, sampled on received segments, "+
				"by local and remote address, service port and local role.",
			flowLabelNames,
		),
		collectErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: "agent",
			Name:      "collect_errors_total",
			Help:      "Failed reads of kernel maps.",
		}),
		collectDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: namespace,
			Subsystem: "agent",
			Name:      "collect_duration_seconds",
			Help:      "Time spent reading kernel maps per collection.",
			Buckets:   prometheus.ExponentialBuckets(0.0005, 2, 12), // 0.5ms .. ~1s
		}),
		programInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: "agent",
			Name:      "bpf_program_info",
			Help:      "Attached eBPF programs (value is always 1).",
		}, []string{"program", "hook", "attach_type"}),
	}

	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: "agent",
		Name:      "build_info",
		Help:      "Build and runtime information about the agent (value is always 1).",
	}, []string{"version", "commit", "goversion", "platform", "kernel"})
	buildInfo.WithLabelValues(info.Version, info.Commit, info.GoVersion, info.Platform, kernel).Set(1)

	m.registry.MustRegister(
		m.retransmits, m.opened, m.closed, m.connectDuration, m.rtt, m.resets, m.collectErrors, m.collectDuration, m.programInfo, buildInfo,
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
func (m *Metrics) AddRetransmits(l collector.RetransmitLabels, delta uint64) {
	m.retransmits.WithLabelValues(l.LocalAddr, l.RemoteAddr, strconv.Itoa(int(l.Port)), string(l.Role), l.State).
		Add(float64(delta))
}

// AddConnectionsOpened implements collector.Sink.
func (m *Metrics) AddConnectionsOpened(l collector.FlowLabels, delta uint64) {
	m.opened.WithLabelValues(flowLabelValues(l)...).Add(float64(delta))
}

// AddConnectionsClosed implements collector.Sink.
func (m *Metrics) AddConnectionsClosed(l collector.FlowLabels, delta uint64) {
	m.closed.WithLabelValues(flowLabelValues(l)...).Add(float64(delta))
}

// ObserveConnectLatency implements collector.Sink.
func (m *Metrics) ObserveConnectLatency(l collector.ConnectLabels, delta hist.Hist) {
	m.connectDuration.add(delta, l.LocalAddr, l.RemoteAddr, strconv.Itoa(int(l.Port)), l.Result)
}

// AddResets implements collector.Sink.
func (m *Metrics) AddResets(l collector.ResetLabels, delta uint64) {
	m.resets.WithLabelValues(l.LocalAddr, l.RemoteAddr, strconv.Itoa(int(l.Port)), string(l.Role), l.Direction).
		Add(float64(delta))
}

// ObserveRTT implements collector.Sink.
func (m *Metrics) ObserveRTT(l collector.FlowLabels, delta hist.Hist) {
	m.rtt.add(delta, flowLabelValues(l)...)
}

func flowLabelValues(l collector.FlowLabels) []string {
	return []string{l.LocalAddr, l.RemoteAddr, strconv.Itoa(int(l.Port)), string(l.Role)}
}

// ObserveCollect implements collector.Sink.
func (m *Metrics) ObserveCollect(d time.Duration, err error) {
	m.collectDuration.Observe(d.Seconds())
	if err != nil {
		m.collectErrors.Inc()
	}
}

var _ collector.Sink = (*Metrics)(nil)
