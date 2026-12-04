package metrics

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
	"github.com/mehdi124/tcplens/internal/version"
)

func newTestMetrics() *Metrics {
	return New(version.Info{Version: "v0.1.0", Commit: "abc", GoVersion: "go1.26", Platform: "linux/amd64"}, "6.8.0")
}

func TestAddRetransmits(t *testing.T) {
	m := newTestMetrics()
	l := collector.RetransmitLabels{LocalAddr: "10.0.0.1", RemoteAddr: "10.0.0.2", Port: 443, Role: flow.RoleClient, State: "ESTABLISHED"}
	m.AddRetransmits(l, 3)
	m.AddRetransmits(l, 2)

	want := `
# HELP tcplens_tcp_retransmits_total TCP segments retransmitted, by local and remote address, service port, local role and TCP state.
# TYPE tcplens_tcp_retransmits_total counter
tcplens_tcp_retransmits_total{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",role="client",state="ESTABLISHED"} 5
`
	if err := testutil.CollectAndCompare(m.retransmits, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

func TestObserveCollect(t *testing.T) {
	m := newTestMetrics()
	m.ObserveCollect(2*time.Millisecond, nil)
	m.ObserveCollect(time.Millisecond, errors.New("boom"))

	if got := testutil.ToFloat64(m.collectErrors); got != 1 {
		t.Errorf("collect errors = %v, want 1", got)
	}
	if got := testutil.CollectAndCount(m.collectDuration); got != 1 {
		t.Errorf("collect duration series = %d, want 1", got)
	}
}

func TestSetPrograms(t *testing.T) {
	m := newTestMetrics()
	m.SetPrograms([]Program{{Name: "old", Hook: "x", AttachType: "kprobe"}})
	m.SetPrograms([]Program{{Name: "retransmit", Hook: "tcp:tcp_retransmit_skb", AttachType: "tp_btf"}})

	want := `
# HELP tcplens_agent_bpf_program_info Attached eBPF programs (value is always 1).
# TYPE tcplens_agent_bpf_program_info gauge
tcplens_agent_bpf_program_info{attach_type="tp_btf",hook="tcp:tcp_retransmit_skb",program="retransmit"} 1
`
	if err := testutil.CollectAndCompare(m.programInfo, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

func TestHandlerServesAllMetrics(t *testing.T) {
	m := newTestMetrics()
	m.AddRetransmits(collector.RetransmitLabels{LocalAddr: "a", RemoteAddr: "b", Port: 80, Role: flow.RoleServer, State: "ESTABLISHED"}, 1)

	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	for _, want := range []string{
		`tcplens_agent_build_info{commit="abc",goversion="go1.26",kernel="6.8.0",platform="linux/amd64",version="v0.1.0"} 1`,
		"tcplens_tcp_retransmits_total{",
		"tcplens_agent_collect_errors_total 0",
		"go_goroutines",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
	problems, err := testutil.GatherAndLint(m.Registry())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint %s: %s", p.Metric, p.Text)
	}
}

func TestConnections(t *testing.T) {
	m := newTestMetrics()
	l := collector.FlowLabels{LocalAddr: "10.0.0.2", RemoteAddr: "10.0.0.9", Port: 5432, Role: flow.RoleServer}
	m.AddConnectionsOpened(l, 4)
	m.AddConnectionsClosed(l, 3)

	want := `
# HELP tcplens_tcp_connections_closed_total Established TCP connections that ended, by local and remote address, service port and local role.
# TYPE tcplens_tcp_connections_closed_total counter
tcplens_tcp_connections_closed_total{local_addr="10.0.0.2",port="5432",remote_addr="10.0.0.9",role="server"} 3
# HELP tcplens_tcp_connections_opened_total TCP connections that completed the handshake, by local and remote address, service port and local role.
# TYPE tcplens_tcp_connections_opened_total counter
tcplens_tcp_connections_opened_total{local_addr="10.0.0.2",port="5432",remote_addr="10.0.0.9",role="server"} 4
`
	if err := testutil.GatherAndCompare(m.Registry(), strings.NewReader(want),
		"tcplens_tcp_connections_opened_total", "tcplens_tcp_connections_closed_total"); err != nil {
		t.Error(err)
	}
}

func TestConnectLatency(t *testing.T) {
	m := newTestMetrics()
	l := collector.ConnectLabels{LocalAddr: "10.0.0.1", RemoteAddr: "10.0.0.2", Port: 443, Result: "ok"}
	var a, b hist.Hist
	a.Record(3)        // le 4µs
	b.Record(1500)     // le 2.048ms
	b.Record(20 << 20) // above the last bound: only in +Inf
	m.ObserveConnectLatency(l, a)
	m.ObserveConnectLatency(l, b)

	body := scrape(t, m)
	for _, want := range []string{
		`tcplens_tcp_connect_duration_seconds_bucket{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",result="ok",le="2e-06"} 0`,
		`tcplens_tcp_connect_duration_seconds_bucket{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",result="ok",le="4e-06"} 1`,
		`tcplens_tcp_connect_duration_seconds_bucket{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",result="ok",le="0.002048"} 2`,
		`tcplens_tcp_connect_duration_seconds_bucket{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",result="ok",le="+Inf"} 3`,
		`tcplens_tcp_connect_duration_seconds_count{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",result="ok"} 3`,
		`tcplens_tcp_connect_duration_seconds_sum{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",result="ok"} 20.973023`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
	if problems, err := testutil.GatherAndLint(m.Registry()); err != nil || len(problems) > 0 {
		t.Errorf("lint: %v %v", problems, err)
	}
}

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

func TestRTT(t *testing.T) {
	m := newTestMetrics()
	var h hist.Hist
	h.Record(20_000) // 20ms: le 32.768ms
	m.ObserveRTT(collector.FlowLabels{LocalAddr: "a", RemoteAddr: "b", Port: 443, Role: flow.RoleClient}, h)

	body := scrape(t, m)
	for _, want := range []string{
		`tcplens_tcp_rtt_seconds_bucket{local_addr="a",port="443",remote_addr="b",role="client",le="0.016384"} 0`,
		`tcplens_tcp_rtt_seconds_bucket{local_addr="a",port="443",remote_addr="b",role="client",le="0.032768"} 1`,
		`tcplens_tcp_rtt_seconds_sum{local_addr="a",port="443",remote_addr="b",role="client"} 0.02`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
}

func TestResets(t *testing.T) {
	m := newTestMetrics()
	m.AddResets(collector.ResetLabels{LocalAddr: "a", RemoteAddr: "b", Port: 443, Role: flow.RoleClient, Direction: "received"}, 2)
	want := `
# HELP tcplens_tcp_resets_total TCP resets sent or received, by local and remote address, service port, local role and direction.
# TYPE tcplens_tcp_resets_total counter
tcplens_tcp_resets_total{direction="received",local_addr="a",port="443",remote_addr="b",role="client"} 2
`
	if err := testutil.CollectAndCompare(m.resets, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}
