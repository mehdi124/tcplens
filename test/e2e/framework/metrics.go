package framework

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// Sample is one value of a scrape. Histograms are flattened into the _bucket, _sum and _count
// samples of the text format.
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// Metrics is the result of one or more scrapes.
type Metrics []Sample

// ParseMetrics parses the Prometheus text format.
func ParseMetrics(r io.Reader) (Metrics, error) {
	p := expfmt.NewTextParser(model.UTF8Validation)
	families, err := p.TextToMetricFamilies(r)
	if err != nil {
		return nil, err
	}
	var out Metrics
	for _, name := range slices.Sorted(maps.Keys(families)) {
		for _, m := range families[name].GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			out = append(out, flatten(name, labels, m)...)
		}
	}
	return out, nil
}

func flatten(name string, labels map[string]string, m *dto.Metric) []Sample {
	switch {
	case m.GetCounter() != nil:
		return []Sample{{name, labels, m.GetCounter().GetValue()}}
	case m.GetGauge() != nil:
		return []Sample{{name, labels, m.GetGauge().GetValue()}}
	case m.GetUntyped() != nil:
		return []Sample{{name, labels, m.GetUntyped().GetValue()}}
	case m.GetHistogram() != nil:
		h := m.GetHistogram()
		out := []Sample{
			{name + "_count", labels, float64(h.GetSampleCount())},
			{name + "_sum", labels, h.GetSampleSum()},
		}
		for _, b := range h.GetBucket() {
			l := maps.Clone(labels)
			l["le"] = fmt.Sprint(b.GetUpperBound())
			out = append(out, Sample{name + "_bucket", l, float64(b.GetCumulativeCount())})
		}
		return out
	}
	return nil
}

// Select returns the samples named name whose labels include every pair of match.
func (ms Metrics) Select(name string, match map[string]string) Metrics {
	var out Metrics
	for _, s := range ms {
		if s.Name == name && matches(s.Labels, match) {
			out = append(out, s)
		}
	}
	return out
}

// Sum adds the values of the samples Select returns.
func (ms Metrics) Sum(name string, match map[string]string) float64 {
	var sum float64
	for _, s := range ms.Select(name, match) {
		sum += s.Value
	}
	return sum
}

// Mean returns sum / count of a histogram over the samples matching match, and false when the
// histogram has no observations.
func (ms Metrics) Mean(histogram string, match map[string]string) (float64, bool) {
	count := ms.Sum(histogram+"_count", match)
	if count == 0 {
		return 0, false
	}
	return ms.Sum(histogram+"_sum", match) / count, true
}

// Describe lists the samples of name, for failure messages.
func (ms Metrics) Describe(name string) string {
	var b strings.Builder
	for _, s := range ms {
		if s.Name != name {
			continue
		}
		pairs := make([]string, 0, len(s.Labels))
		for _, k := range slices.Sorted(maps.Keys(s.Labels)) {
			pairs = append(pairs, fmt.Sprintf("%s=%q", k, s.Labels[k]))
		}
		fmt.Fprintf(&b, "  %s{%s} %g\n", s.Name, strings.Join(pairs, ","), s.Value)
	}
	if b.Len() == 0 {
		return "  (no " + name + " samples)\n"
	}
	return b.String()
}

func matches(labels, match map[string]string) bool {
	for k, v := range match {
		if labels[k] != v {
			return false
		}
	}
	return true
}
