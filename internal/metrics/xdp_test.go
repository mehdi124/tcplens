package metrics

import (
	"errors"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/mehdi124/tcplens/internal/version"
)

type fakeXDP struct {
	counts []XDPCount
	err    error
}

func (f fakeXDP) Counts() ([]XDPCount, error) { return f.counts, f.err }
func (f fakeXDP) Rules() int                  { return 3 }

func TestXDPMetrics(t *testing.T) {
	m := New(version.Info{}, "", Standalone)
	m.EnableXDP(fakeXDP{counts: []XDPCount{
		{Interface: "eth0", Verdict: "passed", Packets: 10},
		{Interface: "eth0", Verdict: "blocked", Packets: 2},
		{Interface: "eth0", Verdict: "blocked", Packets: 1},
	}}, true)
	want := `
# HELP tcplens_xdp_dry_run 1 if the XDP filter only counts what it would drop, 0 if it drops.
# TYPE tcplens_xdp_dry_run gauge
tcplens_xdp_dry_run 1
# HELP tcplens_xdp_rules Rules loaded into the XDP filter.
# TYPE tcplens_xdp_rules gauge
tcplens_xdp_rules 3
`
	if err := testutil.GatherAndCompare(m.Registry(), strings.NewReader(want), "tcplens_xdp_dry_run", "tcplens_xdp_rules"); err != nil {
		t.Error(err)
	}
	mfs, err := m.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, mf := range mfs {
		if mf.GetName() != "tcplens_xdp_packets_total" {
			continue
		}
		for _, s := range mf.GetMetric() {
			got[s.GetLabel()[1].GetValue()] = s.GetCounter().GetValue()
		}
	}
	if got["passed"] != 10 || got["blocked"] != 3 {
		t.Errorf("packets = %v, want passed 10 and blocked 3", got)
	}
}

func TestXDPMetricsReadError(t *testing.T) {
	m := New(version.Info{}, "", Standalone)
	m.EnableXDP(fakeXDP{err: errors.New("map gone")}, false)
	if _, err := m.Registry().Gather(); err == nil || !strings.Contains(err.Error(), "map gone") {
		t.Errorf("Gather() error = %v", err)
	}
}
