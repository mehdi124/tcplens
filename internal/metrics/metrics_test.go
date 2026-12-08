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
	return New(version.Info{Version: "v0.1.0", Commit: "abc", GoVersion: "go1.26", Platform: "linux/amd64"}, "6.8.0", Standalone)
}

func lbl(local, remote string, port uint16, role flow.Role, detail string) collector.Labels {
	return collector.Labels{
		Local: collector.Side{Addr: local}, Remote: collector.Side{Addr: remote},
		Port: port, Role: role, Detail: detail,
	}
}

func TestAddDrops(t *testing.T) {
	m := newTestMetrics()
	l := collector.Labels{Local: collector.Side{Addr: "10.0.0.1"}, Remote: collector.Side{Addr: "10.0.0.2"}, Detail: "no_socket"}
	m.AddDrops(l, 3)
	m.AddDrops(l, 1)

	want := `
# HELP tcplens_tcp_drops_total TCP packets the kernel dropped, by local and remote address and drop reason.
# TYPE tcplens_tcp_drops_total counter
tcplens_tcp_drops_total{local_addr="10.0.0.1",reason="no_socket",remote_addr="10.0.0.2"} 4
`
	if err := testutil.CollectAndCompare(m.Registry(), strings.NewReader(want), "tcplens_tcp_drops_total"); err != nil {
		t.Error(err)
	}
}

func TestAddRetransmits(t *testing.T) {
	m := newTestMetrics()
	l := lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "ESTABLISHED")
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
	m.AddRetransmits(lbl("a", "b", 80, flow.RoleServer, "ESTABLISHED"), 1)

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
	l := lbl("10.0.0.2", "10.0.0.9", 5432, flow.RoleServer, "")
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
	l := lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "ok")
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
	m.ObserveRTT(lbl("a", "b", 443, flow.RoleClient, ""), h)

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
	m.AddResets(lbl("a", "b", 443, flow.RoleClient, "received"), 2)
	want := `
# HELP tcplens_tcp_resets_total TCP resets sent or received, by local and remote address, service port, local role and direction.
# TYPE tcplens_tcp_resets_total counter
tcplens_tcp_resets_total{direction="received",local_addr="a",port="443",remote_addr="b",role="client"} 2
`
	if err := testutil.CollectAndCompare(m.resets, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

func TestKubernetesSchema(t *testing.T) {
	m := New(version.Info{}, "", Kubernetes)
	l := collector.Labels{
		Local:  collector.Side{Namespace: "shop", Pod: "web-1", Workload: "web", Addr: "ignored"},
		Remote: collector.Side{Namespace: "shop", Workload: "db", Kind: "statefulset"},
		Port:   5432, Role: flow.RoleClient, Detail: "ESTABLISHED",
	}
	m.AddRetransmits(l, 2)
	m.ObserveConnectLatency(collector.Labels{Local: l.Local, Remote: l.Remote, Port: 5432, Role: flow.RoleClient, Detail: "ok"}, hist.Hist{})

	want := `
# HELP tcplens_tcp_retransmits_total TCP segments retransmitted, by local pod and remote workload, service port, local role and TCP state.
# TYPE tcplens_tcp_retransmits_total counter
tcplens_tcp_retransmits_total{local_namespace="shop",local_pod="web-1",local_workload="web",port="5432",remote_kind="statefulset",remote_namespace="shop",remote_workload="db",role="client",state="ESTABLISHED"} 2
`
	if err := testutil.CollectAndCompare(m.retransmits, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
	body := scrape(t, m)
	if !strings.Contains(body, `tcplens_tcp_connect_duration_seconds_count{local_namespace="shop",local_pod="web-1",local_workload="web",port="5432",remote_kind="statefulset",remote_namespace="shop",remote_workload="db",result="ok"} 0`) {
		t.Errorf("connect duration missing kubernetes labels:\n%s", body)
	}
	if problems, err := testutil.GatherAndLint(m.Registry()); err != nil || len(problems) > 0 {
		t.Errorf("lint: %v %v", problems, err)
	}
}

func TestExpire(t *testing.T) {
	m := newTestMetrics()
	now := time.Unix(1000, 0)
	m.retransmits.now = func() time.Time { return now }
	old := lbl("a", "b", 80, flow.RoleServer, "ESTABLISHED")
	m.AddRetransmits(old, 1)
	now = now.Add(time.Minute)
	m.AddRetransmits(lbl("a", "c", 80, flow.RoleServer, "ESTABLISHED"), 1)

	m.Expire(now.Add(-30 * time.Second))
	if n := m.retransmits.len(); n != 1 {
		t.Fatalf("series after expire = %d, want 1", n)
	}
	if body := scrape(t, m); strings.Contains(body, `remote_addr="b"`) {
		t.Error("expired series still exported")
	}
	m.AddRetransmits(old, 2)
	if body := scrape(t, m); !strings.Contains(body, `tcplens_tcp_retransmits_total{local_addr="a",port="80",remote_addr="b",role="server",state="ESTABLISHED"} 2`) {
		t.Error("returning series did not restart from zero")
	}
}
