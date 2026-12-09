package collector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/hist"
)

// fakeSource returns one prepared result per collection; the last result repeats.
type fakeSource struct {
	mu      sync.Mutex
	results [][]flow.Count
	errs    []error
	calls   int

	conns   [][]flow.Count
	latency [][]flow.HistCount
	rtt     [][]flow.HistCount
	resets  [][]flow.Count
	drops   [][]flow.Count
	dns     [][]flow.HistCount
	dnsTO   [][]flow.Count
	connErr error
}

func (f *fakeSource) DNS() ([]flow.HistCount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.dns) == 0 {
		return nil, nil
	}
	return f.dns[f.current(len(f.dns))], nil
}

func (f *fakeSource) DNSTimeouts() ([]flow.Count, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.dnsTO) == 0 {
		return nil, nil
	}
	return f.dnsTO[f.current(len(f.dnsTO))], nil
}

// current returns the index of the collection in progress for a list of n results.
func (f *fakeSource) current(n int) int {
	return min(max(f.calls-1, 0), n-1)
}

func (f *fakeSource) Connections() ([]flow.Count, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.connErr != nil || len(f.conns) == 0 {
		return nil, f.connErr
	}
	return f.conns[f.current(len(f.conns))], nil
}

func (f *fakeSource) Drops() ([]flow.Count, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.drops) == 0 {
		return nil, nil
	}
	return f.drops[f.current(len(f.drops))], nil
}

func (f *fakeSource) Resets() ([]flow.Count, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.resets) == 0 {
		return nil, nil
	}
	return f.resets[f.current(len(f.resets))], nil
}

func (f *fakeSource) RTT() ([]flow.HistCount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.rtt) == 0 {
		return nil, nil
	}
	return f.rtt[f.current(len(f.rtt))], nil
}

func (f *fakeSource) ConnectLatency() ([]flow.HistCount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.latency) == 0 {
		return nil, nil
	}
	return f.latency[f.current(len(f.latency))], nil
}

func (f *fakeSource) Retransmits() ([]flow.Count, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(f.calls, len(f.results)-1)
	f.calls++
	var err error
	if i < len(f.errs) {
		err = f.errs[i]
	}
	return f.results[i], err
}

func (f *fakeSource) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeSink struct {
	mu       sync.Mutex
	totals   map[Labels]uint64
	adds     int
	observed []error
	expired  []time.Time
	opened   map[Labels]uint64
	closed   map[Labels]uint64
	latency  map[Labels]hist.Hist
	rtt      map[Labels]hist.Hist
	resets   map[Labels]uint64
	drops    map[Labels]uint64
	dns      map[Labels]hist.Hist
	dnsTO    map[Labels]uint64
}

func (s *fakeSink) ObserveDNS(l Labels, d hist.Hist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.dns[l]
	h.Add(d)
	s.dns[l] = h
}

func (s *fakeSink) AddDNSTimeouts(l Labels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dnsTO[l] += d
}

func newFakeSink() *fakeSink {
	return &fakeSink{
		totals:  map[Labels]uint64{},
		opened:  map[Labels]uint64{},
		closed:  map[Labels]uint64{},
		latency: map[Labels]hist.Hist{},
		rtt:     map[Labels]hist.Hist{},
		resets:  map[Labels]uint64{},
		drops:   map[Labels]uint64{},
		dns:     map[Labels]hist.Hist{},
		dnsTO:   map[Labels]uint64{},
	}
}

func (s *fakeSink) AddConnectionsOpened(l Labels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened[l] += d
}

func (s *fakeSink) AddConnectionsClosed(l Labels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed[l] += d
}

func (s *fakeSink) AddDrops(l Labels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drops[l] += d
}

func (s *fakeSink) AddResets(l Labels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resets[l] += d
}

func (s *fakeSink) ObserveRTT(l Labels, d hist.Hist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.rtt[l]
	h.Add(d)
	s.rtt[l] = h
}

func (s *fakeSink) ObserveConnectLatency(l Labels, d hist.Hist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.latency[l]
	h.Add(d)
	s.latency[l] = h
}

func (s *fakeSink) AddRetransmits(l Labels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.totals[l] += d
	s.adds++
}

func (s *fakeSink) Expire(before time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expired = append(s.expired, before)
}

func (s *fakeSink) ObserveCollect(_ time.Duration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observed = append(s.observed, err)
}

var (
	client   = netip.MustParseAddr("10.0.0.1")
	server   = netip.MustParseAddr("10.0.0.2")
	quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func clientFlow(localPort uint16) flow.Key {
	return flow.Key{Local: client, Remote: server, LocalPort: localPort, RemotePort: 443, Tag: uint8(flow.StateEstablished)}
}

// lbl builds standalone labels.
func lbl(local, remote string, port uint16, role flow.Role, detail string) Labels {
	return Labels{Local: Side{Addr: local}, Remote: Side{Addr: remote}, Port: port, Role: role, Detail: detail}
}

func httpsLabels() Labels { return lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "ESTABLISHED") }

func TestCollectDeltas(t *testing.T) {
	a, b := clientFlow(40001), clientFlow(40002)
	src := &fakeSource{results: [][]flow.Count{
		{{Key: a, Value: 3}},                     // first read: full value is new
		{{Key: a, Value: 5}, {Key: b, Value: 2}}, // a +2, b new +2: same labels, aggregated
		{{Key: a, Value: 5}, {Key: b, Value: 2}}, // unchanged: nothing emitted
		{{Key: a, Value: 1}},                     // a restarted after eviction (+1), b evicted
		{{Key: b, Value: 4}},                     // b re-added: previous value forgotten, +4
	}}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})

	wantTotals := []uint64{3, 7, 7, 8, 12}
	wantAdds := []int{1, 2, 2, 3, 4}
	for i := range wantTotals {
		if err := c.Collect(); err != nil {
			t.Fatalf("collect %d: %v", i, err)
		}
		if got := sink.totals[httpsLabels()]; got != wantTotals[i] {
			t.Errorf("after collect %d: total = %d, want %d", i, got, wantTotals[i])
		}
		if sink.adds != wantAdds[i] {
			t.Errorf("after collect %d: adds = %d, want %d", i, sink.adds, wantAdds[i])
		}
	}
	if len(sink.observed) != len(wantTotals) {
		t.Errorf("ObserveCollect called %d times, want %d", len(sink.observed), len(wantTotals))
	}
}

func TestCollectLabels(t *testing.T) {
	serverSide := flow.Key{
		Local: netip.MustParseAddr("2001:db8::10"), Remote: netip.MustParseAddr("2001:db8::20"),
		LocalPort: 5432, RemotePort: 51000, Tag: uint8(flow.StateFinWait1),
	}
	src := &fakeSource{results: [][]flow.Count{{{Key: serverSide, Value: 1}}}}
	sink := newFakeSink()
	if err := New(src, sink, Config{Logger: quietLog}).Collect(); err != nil {
		t.Fatal(err)
	}
	want := lbl("2001:db8::10", "2001:db8::20", 5432, flow.RoleServer, "FIN_WAIT1")
	if sink.totals[want] != 1 {
		t.Errorf("totals = %+v, want 1 for %+v", sink.totals, want)
	}
}

func TestCollectCustomEphemeralRange(t *testing.T) {
	// With a 1024-2048 ephemeral range, local port 1500 is the client side.
	k := flow.Key{Local: client, Remote: server, LocalPort: 1500, RemotePort: 40000, Tag: uint8(flow.StateEstablished)}
	src := &fakeSource{results: [][]flow.Count{{{Key: k, Value: 1}}}}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog, Ports: flow.EphemeralRange{Low: 1024, High: 2048}})
	if err := c.Collect(); err != nil {
		t.Fatal(err)
	}
	for l := range sink.totals {
		if l.Port != 40000 || l.Role != flow.RoleClient {
			t.Errorf("labels = %+v, want port 40000 role client", l)
		}
	}
}

func TestCollectError(t *testing.T) {
	boom := errors.New("map read failed")
	src := &fakeSource{results: [][]flow.Count{nil, {{Key: clientFlow(40001), Value: 1}}}, errs: []error{boom}}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})

	if err := c.Collect(); !errors.Is(err, boom) {
		t.Fatalf("Collect() error = %v, want %v", err, boom)
	}
	if c.Ready() {
		t.Error("Ready() = true after a failed first collection")
	}
	if len(sink.observed) != 1 || !errors.Is(sink.observed[0], boom) {
		t.Errorf("observed = %v, want [%v]", sink.observed, boom)
	}

	if err := c.Collect(); err != nil {
		t.Fatalf("second Collect: %v", err)
	}
	if !c.Ready() {
		t.Error("Ready() = false after a successful collection")
	}
}

func TestNewDefaults(t *testing.T) {
	c := New(&fakeSource{results: [][]flow.Count{nil}}, newFakeSink(), Config{})
	if c.cfg.Interval != DefaultInterval {
		t.Errorf("Interval = %v, want %v", c.cfg.Interval, DefaultInterval)
	}
	if c.cfg.Ports != flow.DefaultEphemeralRange {
		t.Errorf("Ports = %+v, want default", c.cfg.Ports)
	}
	if c.cfg.Logger == nil {
		t.Error("Logger is nil")
	}
}

func TestRunCollectsUntilCanceled(t *testing.T) {
	src := &fakeSource{results: [][]flow.Count{{{Key: clientFlow(40001), Value: 1}}}}
	sink := newFakeSink()
	c := New(src, sink, Config{Interval: 10 * time.Millisecond, Logger: quietLog})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for src.Calls() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if src.Calls() < 3 {
		t.Errorf("source called %d times, want at least 3", src.Calls())
	}
	if !c.Ready() {
		t.Error("Ready() = false after Run collected")
	}
}

func TestRunLogsErrorsAndContinues(t *testing.T) {
	src := &fakeSource{results: [][]flow.Count{nil}, errs: []error{errors.New("x"), errors.New("x"), errors.New("x")}}
	c := New(src, newFakeSink(), Config{Interval: 5 * time.Millisecond, Logger: quietLog})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	c.Run(ctx)
	if src.Calls() < 4 {
		t.Errorf("source called %d times, want collection to continue after errors", src.Calls())
	}
}

func connKey(localPort uint16, ev flow.ConnEvent) flow.Key {
	return flow.Key{Local: client, Remote: server, LocalPort: localPort, RemotePort: 443, Tag: uint8(ev)}
}

func TestCollectConnections(t *testing.T) {
	src := &fakeSource{
		results: [][]flow.Count{nil},
		conns: [][]flow.Count{
			{{Key: connKey(40001, flow.ConnOpened), Value: 1}, {Key: connKey(40002, flow.ConnOpened), Value: 1}},
			{
				{Key: connKey(40001, flow.ConnOpened), Value: 1}, {Key: connKey(40002, flow.ConnOpened), Value: 1},
				{Key: connKey(40001, flow.ConnClosed), Value: 1},
				{Key: connKey(40003, 99), Value: 5}, // unknown event: ignored
			},
		},
	}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})
	for i := 0; i < 2; i++ {
		if err := c.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	want := lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "")
	if sink.opened[want] != 2 || sink.closed[want] != 1 || len(sink.opened) != 1 || len(sink.closed) != 1 {
		t.Errorf("opened = %v, closed = %v", sink.opened, sink.closed)
	}
}

func TestCollectConnectLatency(t *testing.T) {
	ok := flow.Key{Local: client, Remote: server, LocalPort: 40001, RemotePort: 8080, Tag: uint8(flow.ConnectOK)}
	refused := flow.Key{Local: client, Remote: server, LocalPort: 40002, RemotePort: 8080, Tag: uint8(flow.ConnectRefused)}
	var h1, h2, h3 hist.Hist
	h1.Record(1000)
	h2 = h1
	h2.Record(3000)
	h3.Record(50) // smaller than h2: the entry was evicted and re-created

	src := &fakeSource{
		results: [][]flow.Count{nil},
		latency: [][]flow.HistCount{
			{{Key: ok, Value: h1}, {Key: refused, Value: h1}},
			{{Key: ok, Value: h2}, {Key: refused, Value: h1}},
			{{Key: ok, Value: h3}},
		},
	}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})
	for i := 0; i < 3; i++ {
		if err := c.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	okLabels := lbl("10.0.0.1", "10.0.0.2", 8080, flow.RoleClient, "ok")
	refusedLabels := lbl("10.0.0.1", "10.0.0.2", 8080, flow.RoleClient, "refused")
	if got := sink.latency[okLabels]; got.Count() != 3 || got.SumMicros != 4050 {
		t.Errorf("ok latency = %+v, want 3 values summing to 4050us", got)
	}
	if got := sink.latency[refusedLabels]; got.Count() != 1 {
		t.Errorf("refused latency = %+v, want 1 value", got)
	}
}

func TestCollectPartialFailure(t *testing.T) {
	boom := errors.New("connections map gone")
	src := &fakeSource{results: [][]flow.Count{{{Key: clientFlow(40001), Value: 2}}}, connErr: boom}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})

	err := c.Collect()
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want %v", err, boom)
	}
	if sink.totals[httpsLabels()] != 2 {
		t.Error("retransmits were not emitted when another map failed")
	}
	if c.Ready() {
		t.Error("Ready() = true with a failing map")
	}
}

func TestCollectRTT(t *testing.T) {
	a := flow.Key{Local: client, Remote: server, LocalPort: 40001, RemotePort: 443}
	b := flow.Key{Local: client, Remote: server, LocalPort: 40002, RemotePort: 443}
	var h1, h2 hist.Hist
	h1.Record(20_000)
	h2 = h1
	h2.Record(22_000)

	src := &fakeSource{
		results: [][]flow.Count{nil},
		rtt: [][]flow.HistCount{
			{{Key: a, Value: h1}},
			{{Key: a, Value: h2}, {Key: b, Value: h1}}, // a +1 value, b new: same labels
		},
	}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})
	for i := 0; i < 2; i++ {
		if err := c.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	want := lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "")
	if got := sink.rtt[want]; got.Count() != 3 || got.SumMicros != 62_000 {
		t.Errorf("rtt = %+v, want 3 values summing to 62000us", got)
	}
}

func TestCollectDrops(t *testing.T) {
	// Two flows that differ only in the cgroup share labels; ports and role are not labels.
	a := flow.Key{Local: client, Remote: server, Tag: 3}
	b := flow.Key{Local: client, Remote: server, Tag: 3, Cgroup: 7}
	other := flow.Key{Local: client, Remote: server, Tag: 255}
	src := &fakeSource{
		results: [][]flow.Count{nil},
		drops:   [][]flow.Count{{{Key: a, Value: 2}}, {{Key: a, Value: 5}, {Key: b, Value: 1}, {Key: other, Value: 4}}},
	}
	sink := newFakeSink()
	names := map[uint8]string{3: "no_socket", 255: "other"}
	c := New(src, sink, Config{Logger: quietLog, DropReason: func(tag uint8) string { return names[tag] }})
	for i := 0; i < 2; i++ {
		if err := c.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	side := func(addr string) Side { return Side{Addr: addr} }
	noSocket := Labels{Local: side("10.0.0.1"), Remote: side("10.0.0.2"), Detail: "no_socket"}
	otherL := Labels{Local: side("10.0.0.1"), Remote: side("10.0.0.2"), Detail: "other"}
	if sink.drops[noSocket] != 6 || sink.drops[otherL] != 4 || len(sink.drops) != 2 {
		t.Errorf("drops = %v, want no_socket 6 and other 4", sink.drops)
	}
}

func TestCollectDNS(t *testing.T) {
	ok := flow.Key{Local: client, Remote: server, RemotePort: 53, Tag: 0}
	okOtherPod := flow.Key{Local: client, Remote: server, RemotePort: 53, Tag: 0, Cgroup: 7}
	nx := flow.Key{Local: client, Remote: server, RemotePort: 53, Tag: 3}
	odd := flow.Key{Local: client, Remote: server, RemotePort: 53, Tag: 14}
	var one, two hist.Hist
	one.Record(800)
	two = one
	two.Record(1200)
	src := &fakeSource{
		results: [][]flow.Count{nil},
		dns: [][]flow.HistCount{
			{{Key: ok, Value: one}},
			{{Key: ok, Value: two}, {Key: okOtherPod, Value: one}, {Key: nx, Value: one}, {Key: odd, Value: one}},
		},
		dnsTO: [][]flow.Count{{{Key: flow.Key{Local: client, Remote: server, RemotePort: 53}, Value: 1}},
			{{Key: flow.Key{Local: client, Remote: server, RemotePort: 53}, Value: 3}}},
	}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})
	for i := 0; i < 2; i++ {
		if err := c.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	side := func(addr string) Side { return Side{Addr: addr} }
	l := func(rcode string) Labels {
		return Labels{Local: side("10.0.0.1"), Remote: side("10.0.0.2"), Detail: rcode}
	}
	if got := sink.dns[l("noerror")]; got.Count() != 3 || got.SumMicros != 2800 {
		t.Errorf("noerror = %+v, want 3 values summing to 2800us", got)
	}
	if sink.dns[l("nxdomain")].Count() != 1 || sink.dns[l("rcode_14")].Count() != 1 || len(sink.dns) != 3 {
		t.Errorf("dns = %v", sink.dns)
	}
	if got := sink.dnsTO[l("")]; got != 3 || len(sink.dnsTO) != 1 {
		t.Errorf("timeouts = %v, want 3", sink.dnsTO)
	}
}

func TestDNSResponseCode(t *testing.T) {
	for rcode, want := range map[uint8]string{0: "noerror", 2: "servfail", 3: "nxdomain", 5: "refused", 15: "rcode_15"} {
		if got := DNSResponseCode(rcode); got != want {
			t.Errorf("DNSResponseCode(%d) = %q, want %q", rcode, got, want)
		}
	}
}

func TestCollectDropsDefaultReasonName(t *testing.T) {
	src := &fakeSource{
		results: [][]flow.Count{nil},
		drops:   [][]flow.Count{{{Key: flow.Key{Local: client, Remote: server, Tag: 9}, Value: 1}}},
	}
	sink := newFakeSink()
	if err := New(src, sink, Config{Logger: quietLog}).Collect(); err != nil {
		t.Fatal(err)
	}
	for l := range sink.drops {
		if l.Detail != "reason_9" {
			t.Errorf("reason = %q, want reason_9", l.Detail)
		}
	}
}

func TestCollectResets(t *testing.T) {
	sent := flow.Key{Local: client, Remote: server, LocalPort: 40001, RemotePort: 443, Tag: uint8(flow.ResetSent)}
	recv := flow.Key{Local: client, Remote: server, LocalPort: 40001, RemotePort: 443, Tag: uint8(flow.ResetReceived)}
	src := &fakeSource{
		results: [][]flow.Count{nil},
		resets:  [][]flow.Count{{{Key: sent, Value: 2}}, {{Key: sent, Value: 3}, {Key: recv, Value: 1}}},
	}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog})
	for i := 0; i < 2; i++ {
		if err := c.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	sentL := lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "sent")
	recvL := lbl("10.0.0.1", "10.0.0.2", 443, flow.RoleClient, "received")
	if sink.resets[sentL] != 3 || sink.resets[recvL] != 1 {
		t.Errorf("resets = %v", sink.resets)
	}
}

// podResolver names flows by fake pod identities, to check that the collector uses the resolver
// and aggregates flows that resolve to the same labels.
type podResolver struct{}

func (podResolver) Local(k flow.Key) Side {
	return Side{Namespace: "shop", Pod: "web-" + k.Local.String(), Workload: "web"}
}

func (podResolver) Remote(k flow.Key) Side {
	return Side{Namespace: "shop", Workload: "db", Kind: "statefulset"}
}

func (podResolver) Other() Side { return Side{Workload: Other, Kind: Other} }

func TestCollectUsesResolver(t *testing.T) {
	a := flow.Key{Local: client, Remote: server, LocalPort: 40001, RemotePort: 5432, Tag: uint8(flow.StateEstablished)}
	b := flow.Key{Local: client, Remote: netip.MustParseAddr("10.0.0.3"), LocalPort: 40002, RemotePort: 5432, Tag: uint8(flow.StateEstablished)}
	src := &fakeSource{results: [][]flow.Count{{{Key: a, Value: 2}, {Key: b, Value: 3}}}}
	sink := newFakeSink()
	if err := New(src, sink, Config{Logger: quietLog, Resolver: podResolver{}}).Collect(); err != nil {
		t.Fatal(err)
	}
	want := Labels{
		Local:  Side{Namespace: "shop", Pod: "web-10.0.0.1", Workload: "web"},
		Remote: Side{Namespace: "shop", Workload: "db", Kind: "statefulset"},
		Port:   5432, Role: flow.RoleClient, Detail: "ESTABLISHED",
	}
	if len(sink.totals) != 1 || sink.totals[want] != 5 {
		t.Errorf("totals = %v, want 5 for %+v", sink.totals, want)
	}
}

func TestCollectPeerLimit(t *testing.T) {
	// 10 peers of one local address; 3 get their own labels, 7 are summed into "other".
	counts := make([]flow.Count, 0, 10)
	for i := range 10 {
		counts = append(counts, flow.Count{Key: flow.Key{
			Local: client, Remote: netip.AddrFrom4([4]byte{10, 1, 0, byte(i)}),
			LocalPort: 40000, RemotePort: 443, Tag: uint8(flow.StateEstablished),
		}, Value: 1})
	}
	src := &fakeSource{results: [][]flow.Count{counts}}
	sink := newFakeSink()
	c := New(src, sink, Config{Logger: quietLog, MaxPeers: 3, IdleTimeout: time.Minute})
	now := time.Unix(1000, 0)
	c.now = func() time.Time { return now }
	if err := c.Collect(); err != nil {
		t.Fatal(err)
	}
	if len(sink.totals) != 4 {
		t.Errorf("series = %d, want 3 peers and other: %v", len(sink.totals), sink.totals)
	}
	if got := sink.totals[lbl("10.0.0.1", Other, 443, flow.RoleClient, "ESTABLISHED")]; got != 7 {
		t.Errorf("other = %d, want 7", got)
	}
	if len(sink.expired) != 1 || !sink.expired[0].Equal(now.Add(-time.Minute)) {
		t.Errorf("Expire calls = %v, want one at now-1m", sink.expired)
	}
}
