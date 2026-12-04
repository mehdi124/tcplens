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
)

// fakeSource returns one prepared result per call; the last result repeats.
type fakeSource struct {
	mu      sync.Mutex
	results [][]flow.Count
	errs    []error
	calls   int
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
	totals   map[RetransmitLabels]uint64
	adds     int
	observed []error
}

func newFakeSink() *fakeSink { return &fakeSink{totals: map[RetransmitLabels]uint64{}} }

func (s *fakeSink) AddRetransmits(l RetransmitLabels, d uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.totals[l] += d
	s.adds++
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
	return flow.Key{Local: client, Remote: server, LocalPort: localPort, RemotePort: 443, State: flow.StateEstablished}
}

func httpsLabels() RetransmitLabels {
	return RetransmitLabels{LocalAddr: "10.0.0.1", RemoteAddr: "10.0.0.2", Port: 443, Role: flow.RoleClient, State: "ESTABLISHED"}
}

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
		LocalPort: 5432, RemotePort: 51000, State: flow.StateFinWait1,
	}
	src := &fakeSource{results: [][]flow.Count{{{Key: serverSide, Value: 1}}}}
	sink := newFakeSink()
	if err := New(src, sink, Config{Logger: quietLog}).Collect(); err != nil {
		t.Fatal(err)
	}
	want := RetransmitLabels{LocalAddr: "2001:db8::10", RemoteAddr: "2001:db8::20", Port: 5432, Role: flow.RoleServer, State: "FIN_WAIT1"}
	if sink.totals[want] != 1 {
		t.Errorf("totals = %+v, want 1 for %+v", sink.totals, want)
	}
}

func TestCollectCustomEphemeralRange(t *testing.T) {
	// With a 1024-2048 ephemeral range, local port 1500 is the client side.
	k := flow.Key{Local: client, Remote: server, LocalPort: 1500, RemotePort: 40000, State: flow.StateEstablished}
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
