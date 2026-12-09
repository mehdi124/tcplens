package metrics

import "github.com/prometheus/client_golang/prometheus"

// XDPCount is the number of packets one interface gave one verdict.
type XDPCount struct {
	Interface string
	Verdict   string
	Packets   uint64
}

// XDPStatus reads the state of the XDP packet filter at scrape time.
type XDPStatus interface {
	Counts() ([]XDPCount, error)
	Rules() int
}

// xdpCollector exports the XDP filter's kernel counters when scraped.
type xdpCollector struct {
	status  XDPStatus
	dryRun  bool
	packets *prometheus.Desc
	rules   *prometheus.Desc
	mode    *prometheus.Desc
}

// EnableXDP exports the counters of the XDP packet filter.
func (m *Metrics) EnableXDP(status XDPStatus, dryRun bool) {
	name := func(n string) string { return prometheus.BuildFQName(prefix, "xdp", n) }
	m.registry.MustRegister(&xdpCollector{
		status: status,
		dryRun: dryRun,
		packets: prometheus.NewDesc(name("packets_total"),
			"Packets the XDP filter saw, by interface and verdict: passed, blocked (source in a block rule) "+
				"or rate_limited. In dry-run mode blocked and rate_limited packets were passed.",
			[]string{"interface", "verdict"}, nil),
		rules: prometheus.NewDesc(name("rules"), "Rules loaded into the XDP filter.", nil, nil),
		mode: prometheus.NewDesc(name("dry_run"),
			"1 if the XDP filter only counts what it would drop, 0 if it drops.", nil, nil),
	})
}

func (c *xdpCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.packets
	ch <- c.rules
	ch <- c.mode
}

func (c *xdpCollector) Collect(ch chan<- prometheus.Metric) {
	dry := 0.0
	if c.dryRun {
		dry = 1
	}
	ch <- prometheus.MustNewConstMetric(c.mode, prometheus.GaugeValue, dry)
	ch <- prometheus.MustNewConstMetric(c.rules, prometheus.GaugeValue, float64(c.status.Rules()))
	counts, err := c.status.Counts()
	if err != nil {
		ch <- prometheus.NewInvalidMetric(c.packets, err)
		return
	}
	sums := map[[2]string]uint64{}
	for _, n := range counts {
		sums[[2]string{n.Interface, n.Verdict}] += n.Packets
	}
	for k, v := range sums {
		ch <- prometheus.MustNewConstMetric(c.packets, prometheus.CounterValue, float64(v), k[0], k[1])
	}
}
