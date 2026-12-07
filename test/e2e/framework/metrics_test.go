package framework

import (
	"strings"
	"testing"
)

const scrape = `# TYPE tcplens_tcp_retransmits_total counter
tcplens_tcp_retransmits_total{local_workload="server",remote_workload="client",role="server"} 7
tcplens_tcp_retransmits_total{local_workload="server",remote_workload="other",role="server"} 2
tcplens_tcp_retransmits_total{local_workload="client",remote_workload="server",role="client"} 1
# TYPE tcplens_tcp_rtt_seconds histogram
tcplens_tcp_rtt_seconds_bucket{local_workload="server",le="0.01"} 1
tcplens_tcp_rtt_seconds_bucket{local_workload="server",le="+Inf"} 4
tcplens_tcp_rtt_seconds_sum{local_workload="server"} 0.1
tcplens_tcp_rtt_seconds_count{local_workload="server"} 4
# TYPE tcplens_agent_build_info gauge
tcplens_agent_build_info{version="dev"} 1
`

func TestParseMetrics(t *testing.T) {
	ms, err := ParseMetrics(strings.NewReader(scrape))
	if err != nil {
		t.Fatal(err)
	}

	if got := ms.Sum("tcplens_tcp_retransmits_total", map[string]string{"local_workload": "server"}); got != 9 {
		t.Errorf("server retransmits = %g, want 9", got)
	}
	if got := ms.Sum("tcplens_tcp_retransmits_total", map[string]string{"local_workload": "server", "remote_workload": "client"}); got != 7 {
		t.Errorf("server→client retransmits = %g, want 7", got)
	}
	if got := ms.Sum("tcplens_tcp_retransmits_total", nil); got != 10 {
		t.Errorf("all retransmits = %g, want 10", got)
	}
	if got := ms.Sum("tcplens_tcp_retransmits_total", map[string]string{"local_workload": "nobody"}); got != 0 {
		t.Errorf("unmatched retransmits = %g, want 0", got)
	}
	if got := ms.Sum("tcplens_agent_build_info", map[string]string{"version": "dev"}); got != 1 {
		t.Errorf("build info = %g, want 1", got)
	}
	if got := len(ms.Select("tcplens_tcp_rtt_seconds_bucket", nil)); got != 2 {
		t.Errorf("rtt buckets = %d, want 2", got)
	}

	mean, ok := ms.Mean("tcplens_tcp_rtt_seconds", map[string]string{"local_workload": "server"})
	if !ok || mean != 0.025 {
		t.Errorf("rtt mean = %g, %v; want 0.025, true", mean, ok)
	}
	if _, ok := ms.Mean("tcplens_tcp_rtt_seconds", map[string]string{"local_workload": "client"}); ok {
		t.Error("rtt mean of a workload without observations reported ok")
	}

	d := ms.Describe("tcplens_tcp_retransmits_total")
	if !strings.Contains(d, `local_workload="server",remote_workload="client",role="server"} 7`) {
		t.Errorf("Describe() =\n%s", d)
	}
	if d := ms.Describe("missing"); !strings.Contains(d, "no missing samples") {
		t.Errorf("Describe(missing) = %q", d)
	}
}

func TestParseMetricsInvalid(t *testing.T) {
	if _, err := ParseMetrics(strings.NewReader("not a metric line {\n")); err == nil {
		t.Error("ParseMetrics accepted invalid input")
	}
}
