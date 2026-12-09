// Package top turns two scrapes of tcplens agents into a table of per-second rates per local
// workload (or pod) and peer, for `kubectl tcplens top`. It has no Kubernetes dependency: the
// caller supplies the scraped text.
package top

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// GroupBy selects what the local side of a row is.
type GroupBy string

// Groupings.
const (
	ByWorkload GroupBy = "workload"
	ByPod      GroupBy = "pod"
)

// Key is one row: a local side and a peer. Standalone agents (labels by address) fill Local and
// Peer with addresses and leave the namespaces empty.
type Key struct {
	Namespace string
	Local     string
	PeerNS    string
	Peer      string
	PeerKind  string
}

// field is one quantity a row adds up.
type field int

const (
	fRetransmits field = iota
	fResets
	fDrops
	fOpened
	fConnectFailed
	fRTTSum
	fRTTCount
	fConnectSum
	fConnectCount
	numFields
)

// series is one cumulative value: one field of one label set of one agent.
type series struct {
	key   Key
	field field
	value float64
}

// Snapshot is one scrape of every agent. Values are kept per series, so that a series that
// restarted (an agent restarted, or a series expired) can be told apart from the others.
type Snapshot struct {
	At     time.Time
	series map[string]series // by agent, metric, labels and field
}

// Scrape is the /metrics text of one agent.
type Scrape struct {
	Agent string // agent pod name, to tell identical label sets of two nodes apart
	Body  io.Reader
}

// Metric names read by top.
const (
	metricRetransmits = "tcplens_tcp_retransmits_total"
	metricResets      = "tcplens_tcp_resets_total"
	metricDrops       = "tcplens_tcp_drops_total"
	metricOpened      = "tcplens_tcp_connections_opened_total"
	metricConnect     = "tcplens_tcp_connect_duration_seconds"
	metricRTT         = "tcplens_tcp_rtt_seconds"
)

// Parse reads the /metrics texts of all agents, taken at about the same time.
func Parse(at time.Time, by GroupBy, scrapes ...Scrape) (Snapshot, error) {
	s := Snapshot{At: at, series: map[string]series{}}
	for _, sc := range scrapes {
		parser := expfmt.NewTextParser(model.UTF8Validation)
		families, err := parser.TextToMetricFamilies(sc.Body)
		if err != nil {
			return Snapshot{}, fmt.Errorf("parse metrics of %s: %w", sc.Agent, err)
		}
		for name, f := range families {
			for _, m := range f.GetMetric() {
				s.add(sc.Agent, name, by, m)
			}
		}
	}
	return s, nil
}

func (s Snapshot) add(agent, name string, by GroupBy, m *dto.Metric) {
	labels := map[string]string{}
	var id strings.Builder
	id.WriteString(agent + "\xff" + name)
	for _, l := range m.GetLabel() { // sorted by name
		labels[l.GetName()] = l.GetValue()
		id.WriteString("\xff" + l.GetName() + "=" + l.GetValue())
	}
	key, ok := keyOf(labels, by)
	if !ok {
		return
	}
	set := func(f field, v float64) {
		s.series[id.String()+"\xff"+strconv.Itoa(int(f))] = series{key: key, field: f, value: v}
	}
	switch name {
	case metricRetransmits:
		set(fRetransmits, m.GetCounter().GetValue())
	case metricResets:
		set(fResets, m.GetCounter().GetValue())
	case metricDrops:
		set(fDrops, m.GetCounter().GetValue())
	case metricOpened:
		set(fOpened, m.GetCounter().GetValue())
	case metricConnect:
		h := m.GetHistogram()
		if labels["result"] == "ok" {
			set(fConnectSum, h.GetSampleSum())
			set(fConnectCount, float64(h.GetSampleCount()))
		} else {
			set(fConnectFailed, float64(h.GetSampleCount()))
		}
	case metricRTT:
		h := m.GetHistogram()
		set(fRTTSum, h.GetSampleSum())
		set(fRTTCount, float64(h.GetSampleCount()))
	}
}

func keyOf(l map[string]string, by GroupBy) (Key, bool) {
	if addr, ok := l["local_addr"]; ok { // standalone agent
		return Key{Local: addr, Peer: l["remote_addr"]}, true
	}
	local := l["local_workload"]
	if by == ByPod && l["local_pod"] != "" {
		local = l["local_pod"]
	}
	if local == "" && l["remote_workload"] == "" {
		return Key{}, false
	}
	return Key{
		Namespace: l["local_namespace"], Local: local,
		PeerNS: l["remote_namespace"], Peer: l["remote_workload"], PeerKind: l["remote_kind"],
	}, true
}

// Row is one line of the table. Rates are per second; means are NaN when nothing was observed.
type Row struct {
	Key
	Retransmits, Resets, Drops, Opened, ConnectFailed float64
	RTT, Connect                                      float64 // mean seconds
}

// Rates returns the change from prev to cur per second, for keys with any activity. Changes
// are taken per series and then added up, so a series whose value went down (its agent
// restarted, or the series expired and came back) counts from zero without hiding the others.
// A series new in cur counts from zero too.
func Rates(prev, cur Snapshot) ([]Row, error) {
	secs := cur.At.Sub(prev.At).Seconds()
	if secs <= 0 {
		return nil, errors.New("snapshots must be taken in order")
	}
	sums := map[Key]*[numFields]float64{}
	for id, c := range cur.series {
		delta := c.value
		if p, ok := prev.series[id]; ok && c.value >= p.value {
			delta = c.value - p.value
		}
		t := sums[c.key]
		if t == nil {
			t = &[numFields]float64{}
			sums[c.key] = t
		}
		t[c.field] += delta
	}
	var rows []Row
	for k, t := range sums {
		r := Row{
			Key:           k,
			Retransmits:   t[fRetransmits] / secs,
			Resets:        t[fResets] / secs,
			Drops:         t[fDrops] / secs,
			Opened:        t[fOpened] / secs,
			ConnectFailed: t[fConnectFailed] / secs,
			RTT:           mean(t[fRTTSum], t[fRTTCount]),
			Connect:       mean(t[fConnectSum], t[fConnectCount]),
		}
		if r.active() {
			rows = append(rows, r)
		}
	}
	return rows, nil
}

func mean(sum, count float64) float64 {
	if count == 0 {
		return math.NaN()
	}
	return sum / count
}

func (r Row) active() bool {
	return r.Retransmits > 0 || r.Resets > 0 || r.Drops > 0 || r.Opened > 0 || r.ConnectFailed > 0 ||
		!math.IsNaN(r.RTT) || !math.IsNaN(r.Connect)
}

// Sort columns.
var sortColumns = map[string]func(Row) float64{
	"retransmits": func(r Row) float64 { return r.Retransmits },
	"resets":      func(r Row) float64 { return r.Resets },
	"drops":       func(r Row) float64 { return r.Drops },
	"connections": func(r Row) float64 { return r.Opened },
	"failed":      func(r Row) float64 { return r.ConnectFailed },
	"rtt":         func(r Row) float64 { return nanToNeg(r.RTT) },
	"connect":     func(r Row) float64 { return nanToNeg(r.Connect) },
}

// SortColumns lists the valid --sort values.
func SortColumns() []string {
	out := make([]string, 0, len(sortColumns))
	for k := range sortColumns {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func nanToNeg(v float64) float64 {
	if math.IsNaN(v) {
		return -1
	}
	return v
}

// Sort orders rows by column, highest first, then by name.
func Sort(rows []Row, column string) error {
	val, ok := sortColumns[column]
	if !ok {
		return fmt.Errorf("unknown sort column %q: want one of %s", column, strings.Join(SortColumns(), ", "))
	}
	slices.SortStableFunc(rows, func(a, b Row) int {
		if c := cmp.Compare(val(b), val(a)); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Local, b.Local),
			cmp.Compare(a.PeerNS, b.PeerNS), cmp.Compare(a.Peer, b.Peer))
	})
	return nil
}

// Filter keeps rows whose local namespace is namespace; empty keeps all.
func Filter(rows []Row, namespace string) []Row {
	if namespace == "" {
		return rows
	}
	var out []Row
	for _, r := range rows {
		if r.Namespace == namespace {
			out = append(out, r)
		}
	}
	return out
}

// Write prints rows as an aligned table, at most limit rows (0 for all).
func Write(w io.Writer, rows []Row, by GroupBy, limit int) error {
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	local := strings.ToUpper(string(by))
	fmt.Fprintf(tw, "NAMESPACE\t%s\tPEER\tRETRANS/s\tRESETS/s\tDROPS/s\tCONN/s\tFAILED/s\tRTT\tCONNECT\t\n", local)
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n",
			dash(r.Namespace), r.Local, peer(r.Key),
			rate(r.Retransmits), rate(r.Resets), rate(r.Drops), rate(r.Opened), rate(r.ConnectFailed),
			duration(r.RTT), duration(r.Connect))
	}
	return tw.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// peer formats the peer as namespace/name (kind).
func peer(k Key) string {
	name := k.Peer
	if k.PeerNS != "" && k.PeerNS != k.Namespace {
		name = k.PeerNS + "/" + name
	}
	if k.PeerKind != "" {
		name += " (" + k.PeerKind + ")"
	}
	return name
}

func rate(v float64) string {
	switch {
	case v == 0:
		return "-"
	case v < 0.01:
		return "<0.01"
	case v < 10:
		return fmt.Sprintf("%.2f", v)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

func duration(secs float64) string {
	if math.IsNaN(secs) {
		return "-"
	}
	d := time.Duration(secs * float64(time.Second))
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
	default:
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
}
