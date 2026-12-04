package metrics

import (
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/mehdi124/tcplens/internal/hist"
)

// histVec is a histogram metric fed with bucket counts aggregated in the kernel, instead of with
// single observations like prometheus.HistogramVec. It keeps the cumulative histogram of every
// label set and exposes them as constant histograms.
type histVec struct {
	desc *prometheus.Desc

	mu     sync.Mutex
	series map[string]*histSeries
}

type histSeries struct {
	labels []string
	h      hist.Hist
}

func newHistVec(name, help string, labels []string) *histVec {
	return &histVec{
		desc:   prometheus.NewDesc(name, help, labels, nil),
		series: map[string]*histSeries{},
	}
}

// add merges delta into the histogram of the given label values.
func (v *histVec) add(delta hist.Hist, labelValues ...string) {
	key := strings.Join(labelValues, "\xff")
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.series[key]
	if !ok {
		s = &histSeries{labels: labelValues}
		v.series[key] = s
	}
	s.h.Add(delta)
}

// Describe implements prometheus.Collector.
func (v *histVec) Describe(ch chan<- *prometheus.Desc) { ch <- v.desc }

// Collect implements prometheus.Collector.
func (v *histVec) Collect(ch chan<- prometheus.Metric) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range v.series {
		ch <- prometheus.MustNewConstHistogram(v.desc, s.h.Count(), s.h.Sum(), s.h.Buckets(), s.labels...)
	}
}
