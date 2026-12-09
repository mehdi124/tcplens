package top

import (
	"bytes"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

const k8sLabels = `local_namespace="shop",local_pod="%s",local_workload="checkout",remote_namespace="shop",remote_workload="payments",remote_kind="service"`

// scrape builds one agent's /metrics for two checkout pods talking to payments.
func scrape(retrans, resets, drops, opened, failed, rttSum, rttCount, connSum, connCount float64) string {
	pods := []string{"checkout-a", "checkout-b"}
	var b strings.Builder
	each := func(typ, name string, line func(l string) string) {
		b.WriteString("# TYPE " + name + " " + typ + "\n")
		for _, pod := range pods {
			b.WriteString(line(strings.Replace(k8sLabels, "%s", pod, 1)))
		}
	}
	counter := func(name, extra string, v float64) {
		each("counter", name, func(l string) string { return name + "{" + l + extra + "} " + f(v) + "\n" })
	}
	counter("tcplens_tcp_retransmits_total", `,port="8080",role="client",state="ESTABLISHED"`, retrans)
	counter("tcplens_tcp_resets_total", `,port="8080",role="client",direction="received"`, resets)
	counter("tcplens_tcp_drops_total", `,reason="no_socket"`, drops)
	counter("tcplens_tcp_connections_opened_total", `,port="8080",role="client"`, opened)
	each("histogram", "tcplens_tcp_connect_duration_seconds", func(l string) string {
		n := "tcplens_tcp_connect_duration_seconds"
		ok, ref := l+`,port="8080",result="ok"`, l+`,port="8080",result="refused"`
		return n + "_bucket{" + ok + `,le="+Inf"} ` + f(connCount) + "\n" +
			n + "_sum{" + ok + "} " + f(connSum) + "\n" +
			n + "_count{" + ok + "} " + f(connCount) + "\n" +
			n + "_bucket{" + ref + `,le="+Inf"} ` + f(failed) + "\n" +
			n + "_sum{" + ref + "} 0\n" +
			n + "_count{" + ref + "} " + f(failed) + "\n"
	})
	each("histogram", "tcplens_tcp_rtt_seconds", func(l string) string {
		n, x := "tcplens_tcp_rtt_seconds", l+`,port="8080",role="client"`
		return n + "_bucket{" + x + `,le="+Inf"} ` + f(rttCount) + "\n" +
			n + "_sum{" + x + "} " + f(rttSum) + "\n" +
			n + "_count{" + x + "} " + f(rttCount) + "\n"
	})
	return b.String()
}

func f(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// snap parses one scrape per agent; agents are named agent-0, agent-1, ...
func snap(t *testing.T, at time.Time, by GroupBy, texts ...string) Snapshot {
	t.Helper()
	scrapes := make([]Scrape, len(texts))
	for i, s := range texts {
		scrapes[i] = Scrape{Agent: "agent-" + strconv.Itoa(i), Body: strings.NewReader(s)}
	}
	s, err := Parse(at, by, scrapes...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestRatesByWorkload(t *testing.T) {
	t0 := time.Unix(1000, 0)
	prev := snap(t, t0, ByWorkload, scrape(10, 1, 0, 100, 0, 0.5, 100, 0.1, 100))
	// 10 s later: per pod +20 retransmits, +2 resets, +5 drops, +50 opened, +3 refused,
	// RTT +50 samples summing 1 s (20 ms), connect +50 summing 0.05 s (1 ms).
	cur := snap(t, t0.Add(10*time.Second), ByWorkload, scrape(30, 3, 5, 150, 3, 1.5, 150, 0.15, 150))

	rows, err := Rates(prev, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one checkout -> payments row", rows)
	}
	r := rows[0]
	want := Key{Namespace: "shop", Local: "checkout", PeerNS: "shop", Peer: "payments", PeerKind: "service"}
	if r.Key != want {
		t.Errorf("key = %+v, want %+v", r.Key, want)
	}
	// Two pods, so every per-pod change doubles.
	for name, got := range map[string][2]float64{
		"retransmits": {r.Retransmits, 4}, "resets": {r.Resets, 0.4}, "drops": {r.Drops, 1},
		"opened": {r.Opened, 10}, "failed": {r.ConnectFailed, 0.6},
		"rtt": {r.RTT, 0.02}, "connect": {r.Connect, 0.001},
	} {
		if !near(got[0], got[1]) {
			t.Errorf("%s = %v, want %v", name, got[0], got[1])
		}
	}
}

func TestRatesByPod(t *testing.T) {
	t0 := time.Unix(1000, 0)
	prev := snap(t, t0, ByPod, scrape(0, 0, 0, 0, 0, 0, 0, 0, 0))
	cur := snap(t, t0.Add(time.Second), ByPod, scrape(1, 0, 0, 0, 0, 0, 0, 0, 0))
	rows, _ := Rates(prev, cur)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want one per pod", len(rows))
	}
	for _, r := range rows {
		if !strings.HasPrefix(r.Local, "checkout-") || r.Retransmits != 1 {
			t.Errorf("row = %+v", r)
		}
	}
}

func TestRatesAcrossAgentsAndResets(t *testing.T) {
	t0 := time.Unix(1000, 0)
	// Two agents report identical label sets (as node-level "host" series do). Agent 0 counts
	// 10 -> 12 per pod; agent 1 restarted, its counters went 50 -> 4 per pod. The restart must
	// count as 4 without hiding agent 0's +2: 2 pods * (2 + 4) = 12 per second.
	prev := snap(t, t0, ByWorkload, scrape(10, 0, 0, 0, 0, 0, 0, 0, 0), scrape(50, 0, 0, 0, 0, 0, 0, 0, 0))
	cur := snap(t, t0.Add(time.Second), ByWorkload, scrape(12, 0, 0, 0, 0, 0, 0, 0, 0), scrape(4, 0, 0, 0, 0, 0, 0, 0, 0))
	rows, err := Rates(prev, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Retransmits != 12 {
		t.Fatalf("rows = %+v, want 12 retransmits/s", rows)
	}
}

func TestRatesSkipsIdlePairs(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := scrape(5, 1, 1, 1, 1, 1, 1, 1, 1)
	rows, _ := Rates(snap(t, t0, ByWorkload, s), snap(t, t0.Add(time.Second), ByWorkload, s))
	if len(rows) != 0 {
		t.Errorf("rows = %+v, want none for unchanged counters", rows)
	}
	if _, err := Rates(snap(t, t0, ByWorkload, s), snap(t, t0, ByWorkload, s)); err == nil {
		t.Error("Rates accepted snapshots taken at the same time")
	}
}

func TestStandaloneAgents(t *testing.T) {
	t0 := time.Unix(1000, 0)
	text := func(v string) string {
		return "# TYPE tcplens_tcp_retransmits_total counter\n" +
			`tcplens_tcp_retransmits_total{local_addr="10.0.0.1",port="443",remote_addr="10.0.0.2",role="client",state="ESTABLISHED"} ` + v + "\n"
	}
	rows, _ := Rates(snap(t, t0, ByWorkload, text("1")), snap(t, t0.Add(2*time.Second), ByWorkload, text("5")))
	if len(rows) != 1 || rows[0].Local != "10.0.0.1" || rows[0].Peer != "10.0.0.2" || rows[0].Retransmits != 2 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestSortFilterWrite(t *testing.T) {
	rows := []Row{
		{Key: Key{Namespace: "a", Local: "x", Peer: "p"}, Retransmits: 1, RTT: math.NaN(), Connect: math.NaN()},
		{Key: Key{Namespace: "b", Local: "y", PeerNS: "c", Peer: "q", PeerKind: "deployment"}, Retransmits: 5, RTT: 0.0021, Connect: 0.0000_5},
		{Key: Key{Namespace: "a", Local: "z", Peer: "1.2.3.4", PeerKind: "external"}, Drops: 20, RTT: 1.5, Connect: math.NaN()},
	}
	if err := Sort(rows, "retransmits"); err != nil {
		t.Fatal(err)
	}
	if rows[0].Local != "y" || rows[1].Local != "x" || rows[2].Local != "z" {
		t.Errorf("sorted by retransmits: %v %v %v", rows[0].Local, rows[1].Local, rows[2].Local)
	}
	if err := Sort(rows, "rtt"); err != nil || rows[0].Local != "z" || rows[2].Local != "x" {
		t.Errorf("sorted by rtt: %v", rows)
	}
	if err := Sort(rows, "bytes"); err == nil || !strings.Contains(err.Error(), "retransmits") {
		t.Errorf("Sort(bytes) error = %v", err)
	}

	var buf bytes.Buffer
	if err := Write(&buf, Filter(rows, "b"), ByWorkload, 0); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"NAMESPACE", "WORKLOAD", "RETRANS/s", "c/q (deployment)", "5.00", "2.1ms", "50µs"} {
		if !strings.Contains(out, want) {
			t.Errorf("table missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "1.2.3.4") {
		t.Errorf("filter kept namespace a:\n%s", out)
	}

	buf.Reset()
	_ = Write(&buf, rows, ByPod, 1)
	if lines := strings.Count(buf.String(), "\n"); lines != 2 {
		t.Errorf("limit 1 printed %d lines:\n%s", lines, buf.String())
	}
	if !strings.Contains(buf.String(), "POD") || !strings.Contains(buf.String(), "1.50s") || !strings.Contains(buf.String(), "20") {
		t.Errorf("unexpected table:\n%s", buf.String())
	}
}
