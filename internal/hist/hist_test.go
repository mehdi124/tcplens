package hist

import (
	"math"
	"testing"
)

func TestRecordSlots(t *testing.T) {
	tests := []struct {
		us   uint64
		slot int
	}{
		{0, 0}, {1, 0}, {2, 1}, {3, 1}, {4, 2}, {1023, 9}, {1024, 10},
		{50_000, 15}, // 50ms: 2^15 = 32768 <= 50000 < 65536
		{1 << 23, 23},
		{math.MaxUint32, 23},
	}
	for _, tt := range tests {
		var h Hist
		h.Record(tt.us)
		if h.Slots[tt.slot] != 1 || h.Count() != 1 {
			t.Errorf("Record(%d): slots %v, want slot %d", tt.us, h.Slots, tt.slot)
		}
		if h.SumMicros != tt.us {
			t.Errorf("Record(%d): sum %d", tt.us, h.SumMicros)
		}
	}
}

func TestAddSub(t *testing.T) {
	var a, b Hist
	a.Record(10)
	a.Record(100)
	b = a
	b.Record(1000)

	d, ok := b.Sub(a)
	if !ok || d.Count() != 1 || d.SumMicros != 1000 || d.Slots[9] != 1 {
		t.Errorf("Sub = %+v, %v", d, ok)
	}

	var sum Hist
	sum.Add(a)
	sum.Add(d)
	if sum != b {
		t.Errorf("Add: got %+v, want %+v", sum, b)
	}

	if _, ok := a.Sub(b); ok {
		t.Error("Sub of a smaller histogram should report a restart")
	}
	var lowSum Hist
	lowSum.Slots = b.Slots
	if _, ok := lowSum.Sub(b); ok {
		t.Error("Sub with a smaller sum should report a restart")
	}
	if !(Hist{}).IsZero() || a.IsZero() {
		t.Error("IsZero")
	}
}

func TestBuckets(t *testing.T) {
	bounds := UpperBounds()
	if len(bounds) != Slots-1 {
		t.Fatalf("len(UpperBounds) = %d", len(bounds))
	}
	if bounds[0] != 2e-6 || math.Abs(bounds[len(bounds)-1]-8.388608) > 1e-9 {
		t.Errorf("bounds = %v .. %v", bounds[0], bounds[len(bounds)-1])
	}

	var h Hist
	h.Record(1)        // slot 0, le 2µs
	h.Record(50_000)   // slot 15, le 65.536ms
	h.Record(50_000)   // slot 15
	h.Record(20 << 20) // last slot, only in +Inf
	b := h.Buckets()
	if b[2e-6] != 1 || b[0.032768] != 1 || b[0.065536] != 3 || b[bounds[len(bounds)-1]] != 3 {
		t.Errorf("buckets = %v", b)
	}
	if h.Count() != 4 {
		t.Errorf("count = %d", h.Count())
	}
	if math.Abs(h.Sum()-(1+100_000+20<<20)/1e6) > 1e-9 {
		t.Errorf("sum = %v", h.Sum())
	}
}
