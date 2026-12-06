package metrics

import (
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/hist"
)

// series is the cumulative value of one label set.
type series[V any] struct {
	labels  []string
	value   V
	updated time.Time
}

// flowVec keeps the cumulative value of every label set of one flow metric and exposes them as
// constant metrics. Values are aggregated in the kernel, so they arrive as deltas instead of as
// single observations, which prometheus.CounterVec and HistogramVec cannot take for histograms.
type flowVec[V any] struct {
	desc   *prometheus.Desc
	labels flowLabels
	merge  func(*V, V)
	metric func(*prometheus.Desc, V, []string) prometheus.Metric
	now    func() time.Time

	mu     sync.Mutex
	series map[string]*series[V]
}

func newFlowVec[V any](name, help string, labels flowLabels, merge func(*V, V),
	metric func(*prometheus.Desc, V, []string) prometheus.Metric,
) *flowVec[V] {
	return &flowVec[V]{
		desc:   prometheus.NewDesc(name, help, labels.names(), nil),
		labels: labels,
		merge:  merge,
		metric: metric,
		now:    time.Now,
		series: map[string]*series[V]{},
	}
}

// add merges delta into the series of the given labels.
func (v *flowVec[V]) add(l collector.Labels, delta V) {
	values := v.labels.values(l)
	key := strings.Join(values, "\xff")
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.series[key]
	if !ok {
		s = &series[V]{labels: values}
		v.series[key] = s
	}
	v.merge(&s.value, delta)
	s.updated = v.now()
}

// expire drops series not updated since before. A series that comes back starts from zero,
// which Prometheus handles as a counter reset.
func (v *flowVec[V]) expire(before time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, s := range v.series {
		if s.updated.Before(before) {
			delete(v.series, k)
		}
	}
}

// len returns the number of series.
func (v *flowVec[V]) len() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.series)
}

// Describe implements prometheus.Collector.
func (v *flowVec[V]) Describe(ch chan<- *prometheus.Desc) { ch <- v.desc }

// Collect implements prometheus.Collector.
func (v *flowVec[V]) Collect(ch chan<- prometheus.Metric) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range v.series {
		ch <- v.metric(v.desc, s.value, s.labels)
	}
}

func newCounterVec(name, help string, labels flowLabels) *flowVec[uint64] {
	return newFlowVec(name, help, labels,
		func(sum *uint64, d uint64) { *sum += d },
		func(desc *prometheus.Desc, v uint64, labels []string) prometheus.Metric {
			return prometheus.MustNewConstMetric(desc, prometheus.CounterValue, float64(v), labels...)
		})
}

func newHistVec(name, help string, labels flowLabels) *flowVec[hist.Hist] {
	return newFlowVec(name, help, labels,
		func(sum *hist.Hist, d hist.Hist) { sum.Add(d) },
		func(desc *prometheus.Desc, h hist.Hist, labels []string) prometheus.Metric {
			return prometheus.MustNewConstHistogram(desc, h.Count(), h.Sum(), h.Buckets(), labels...)
		})
}
