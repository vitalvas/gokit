package prometheus

import (
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// Collector is a custom source of metrics, registered with Registry.Register.
// Describe sends every Desc the collector can produce; Collect sends the
// current metrics. Both may be called concurrently.
type Collector interface {
	Describe(chan<- *Desc)
	Collect(chan<- Metric)
}

// Metric is one series (or one histogram or summary) sent by
// Collector.Collect: a metric from NewConstMetric, NewConstSummary, or
// NewMetricWithTimestamp, or an existing Counter, Gauge, Histogram, or Summary.
type Metric interface {
	expose() (desc, []sample)
}

// Desc describes a metric family: its name, help, and label names.
type Desc struct {
	d desc
}

// NewDesc creates a Desc. Invalid names are reported by Err, Register, and
// NewConstMetric.
func NewDesc(fqName, help string, variableLabels []string, constLabels Labels) *Desc {
	return &Desc{d: desc{
		fqName:      fqName,
		help:        help,
		constLabels: sortedLabels(constLabels),
		varLabels:   slices.Clone(variableLabels),
	}}
}

// Err reports an invalid metric name, label name, or const label value.
func (d *Desc) Err() error {
	return d.d.validate()
}

// ValueType selects the type of a metric from NewConstMetric.
type ValueType int

const (
	CounterValue ValueType = 1
	GaugeValue   ValueType = 2
	UntypedValue ValueType = 3
)

func (v ValueType) metricType() (metricType, error) {
	switch v {
	case CounterValue:
		return typeCounter, nil
	case GaugeValue:
		return typeGauge, nil
	case UntypedValue:
		return typeUntyped, nil
	default:
		return "", fmt.Errorf("prometheus: unknown value type %d", v)
	}
}

type constMetric struct {
	d       desc
	samples []sample
}

// expose returns a copy: NewMetricWithTimestamp writes into the slice.
func (m *constMetric) expose() (desc, []sample) { return m.d, slices.Clone(m.samples) }

// NewConstMetric creates a metric with a fixed value, typically built fresh in
// Collector.Collect. It returns an error for an invalid Desc, an unknown
// ValueType, or label values that do not match the Desc.
func NewConstMetric(d *Desc, valueType ValueType, value float64, labelValues ...string) (Metric, error) {
	if err := d.Err(); err != nil {
		return nil, err
	}
	typ, err := valueType.metricType()
	if err != nil {
		return nil, err
	}
	if err := d.d.checkLabelValues(labelValues); err != nil {
		return nil, err
	}
	md := d.d
	md.typ = typ
	return &constMetric{
		d: md,
		samples: []sample{{
			name:   md.fqName,
			labels: md.labelsFor(labelValues),
			value:  value,
		}},
	}, nil
}

type timestampedMetric struct {
	Metric
	t time.Time
}

func (m timestampedMetric) expose() (desc, []sample) {
	d, samples := m.Metric.expose()
	for i := range samples {
		samples[i].timestamp = m.t
	}
	return d, samples
}

// NewMetricWithTimestamp returns m exposed with an explicit timestamp. Prometheus
// does not mark such series stale when they disappear and, by default, rejects
// samples older than about an hour. A zero t exposes no timestamp.
func NewMetricWithTimestamp(t time.Time, m Metric) Metric {
	return timestampedMetric{
		Metric: m,
		t:      t,
	}
}

// DescribeByCollect implements Collector.Describe by running Collect and
// sending the Desc of every collected metric.
func DescribeByCollect(c Collector, descs chan<- *Desc) {
	for _, m := range drain(c.Collect, c) {
		d, _ := m.expose()
		descs <- &Desc{d: d}
	}
}

// drain runs fn on its own goroutine and gathers what it sends. A panic in a
// user Collector is logged instead of crashing the process.
func drain[T any](fn func(chan<- T), c Collector) []T {
	ch := make(chan T)
	go func() {
		defer close(ch)
		defer func() {
			if r := recover(); r != nil {
				slog.Error("prometheus: collector panicked", "collector", fmt.Sprintf("%T", c), "panic", r)
			}
		}()
		fn(ch)
	}()
	var out []T
	for v := range ch {
		out = append(out, v)
	}
	return out
}

// customCollector adapts a user Collector to the registry.
type customCollector struct {
	c Collector
}

func (cc *customCollector) describe() []desc {
	var descs []desc
	for _, d := range drain(cc.c.Describe, cc.c) {
		if d != nil && !slices.ContainsFunc(descs, func(x desc) bool { return x.fqName == d.d.fqName }) {
			descs = append(descs, d.d)
		}
	}
	return descs
}

type collectedFamily struct {
	d      desc
	groups [][]sample
	seen   map[string]struct{}
}

// collect groups the metrics into families. A metric whose type conflicts
// with its family, or that repeats a series, is dropped: either would make
// Prometheus reject the whole scrape.
func (cc *customCollector) collect() []metricFamily {
	byName := make(map[string]*collectedFamily)
	for _, m := range drain(cc.c.Collect, cc.c) {
		d, samples := m.expose()
		f, ok := byName[d.fqName]
		if !ok {
			f = &collectedFamily{
				d:    d,
				seen: make(map[string]struct{}),
			}
			byName[d.fqName] = f
		}
		if d.typ != f.d.typ {
			slog.Warn("prometheus: collected metric has a conflicting type, dropped", "metric", d.fqName, "type", d.typ, "want", f.d.typ)
			continue
		}
		key := seriesKey(samples[0].labels)
		if _, dup := f.seen[key]; dup {
			slog.Warn("prometheus: collected series is a duplicate, dropped", "metric", d.fqName)
			continue
		}
		f.seen[key] = struct{}{}
		f.groups = append(f.groups, samples)
	}

	fams := make([]metricFamily, 0, len(byName))
	for _, f := range byName {
		slices.SortFunc(f.groups, func(a, b []sample) int { return slices.CompareFunc(a[0].labels, b[0].labels, compareLabelValue) })
		fams = append(fams, metricFamily{
			desc:    f.d,
			samples: slices.Concat(f.groups...),
		})
	}
	return fams
}

func seriesKey(labels []labelPair) string {
	parts := make([]string, 0, 2*len(labels))
	for _, l := range labels {
		parts = append(parts, l.name, l.value)
	}
	return childKey(parts)
}
