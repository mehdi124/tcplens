// Package hist converts the log2 histograms aggregated in the kernel (bpf/hist.h) into
// Prometheus histogram buckets.
//
// Slot i counts values v (in microseconds) with floor(log2(v)) == i, so slot i covers
// [2^i, 2^(i+1)) µs and slot 0 also holds 0. The last slot holds everything at or above
// 2^(Slots-1) µs and maps to the +Inf bucket.
package hist

import "math"

// Slots is the number of slots per histogram. It must match TCPLENS_HIST_SLOTS in bpf/hist.h.
const Slots = 24

// Hist is one kernel histogram, summed across CPUs.
type Hist struct {
	Slots     [Slots]uint64
	SumMicros uint64
}

// Count returns the number of recorded values.
func (h Hist) Count() uint64 {
	var n uint64
	for _, v := range h.Slots {
		n += v
	}
	return n
}

// Sum returns the sum of recorded values in seconds.
func (h Hist) Sum() float64 { return float64(h.SumMicros) / 1e6 }

// IsZero reports whether nothing was recorded.
func (h Hist) IsZero() bool { return h == Hist{} }

// Add adds o to h.
func (h *Hist) Add(o Hist) {
	for i := range h.Slots {
		h.Slots[i] += o.Slots[i]
	}
	h.SumMicros += o.SumMicros
}

// Sub returns h - prev. ok is false if any slot or the sum went down, which means the kernel
// entry was evicted and re-created; the caller should then use h in full.
func (h Hist) Sub(prev Hist) (delta Hist, ok bool) {
	if h.SumMicros < prev.SumMicros {
		return Hist{}, false
	}
	for i := range h.Slots {
		if h.Slots[i] < prev.Slots[i] {
			return Hist{}, false
		}
		delta.Slots[i] = h.Slots[i] - prev.Slots[i]
	}
	delta.SumMicros = h.SumMicros - prev.SumMicros
	return delta, true
}

// Record adds one value in microseconds, exactly as the kernel does. It is used by tests and
// fakes.
func (h *Hist) Record(us uint64) {
	slot := 0
	if us > 0 {
		slot = int(math.Floor(math.Log2(float64(us))))
	}
	if slot >= Slots {
		slot = Slots - 1
	}
	h.Slots[slot]++
	h.SumMicros += us
}

// upperBounds holds the Prometheus "le" bound of every slot but the last, in seconds.
var upperBounds = func() [Slots - 1]float64 {
	var b [Slots - 1]float64
	for i := range b {
		b[i] = float64(uint64(1)<<(i+1)) / 1e6
	}
	return b
}()

// UpperBounds returns the finite bucket bounds in seconds: 2µs, 4µs, ... ~8.4s.
func UpperBounds() []float64 { return upperBounds[:] }

// Buckets returns cumulative counts keyed by upper bound in seconds, as expected by
// prometheus.NewConstHistogram. The last slot is only part of the total count (+Inf).
func (h Hist) Buckets() map[float64]uint64 {
	out := make(map[float64]uint64, len(upperBounds))
	var cum uint64
	for i, le := range upperBounds {
		cum += h.Slots[i]
		out[le] = cum
	}
	return out
}
