package prometheus

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// CounterVec is a set of Counters that share a name and differ by label values.
type CounterVec struct {
	*MetricVec
}

// NewCounterVec creates a CounterVec over the given label names.
func NewCounterVec(opts CounterOpts, labelNames []string) *CounterVec {
	d := newDesc(Opts(opts), typeCounter, labelNames)
	return &CounterVec{newMetricVec(d, func(labels []labelPair) sampler {
		return &CounterMetric{
			desc:   d,
			labels: labels,
		}
	})}
}

// GetMetricWithLabelValues returns the Counter for the label values, creating
// it on first use.
func (v *CounterVec) GetMetricWithLabelValues(lvs ...string) (Counter, error) {
	m, err := v.get(lvs)
	if err != nil {
		return nil, err
	}
	return m.(Counter), nil
}

// GetMetricWith returns the Counter for the labels, creating it on first use.
func (v *CounterVec) GetMetricWith(labels Labels) (Counter, error) {
	lvs, err := v.valuesFrom(labels)
	if err != nil {
		return nil, err
	}
	return v.GetMetricWithLabelValues(lvs...)
}

// WithLabelValues is GetMetricWithLabelValues without the error. On a lookup
// error it logs the vec's first error and returns a Counter that is never
// exported, so updates to it are discarded.
func (v *CounterVec) WithLabelValues(lvs ...string) Counter {
	c, err := v.GetMetricWithLabelValues(lvs...)
	return discardOnError(v.MetricVec, c, err, discardCounter)
}

// With is GetMetricWith without the error, with the same fallback as
// WithLabelValues.
func (v *CounterVec) With(labels Labels) Counter {
	c, err := v.GetMetricWith(labels)
	return discardOnError(v.MetricVec, c, err, discardCounter)
}

// GaugeVec is a set of Gauges that share a name and differ by label values.
type GaugeVec struct {
	*MetricVec
}

// NewGaugeVec creates a GaugeVec over the given label names.
func NewGaugeVec(opts GaugeOpts, labelNames []string) *GaugeVec {
	d := newDesc(Opts(opts), typeGauge, labelNames)
	return &GaugeVec{newMetricVec(d, func(labels []labelPair) sampler {
		return &GaugeMetric{
			desc:   d,
			labels: labels,
		}
	})}
}

// GetMetricWithLabelValues returns the Gauge for the label values, creating it
// on first use.
func (v *GaugeVec) GetMetricWithLabelValues(lvs ...string) (Gauge, error) {
	m, err := v.get(lvs)
	if err != nil {
		return nil, err
	}
	return m.(Gauge), nil
}

// GetMetricWith returns the Gauge for the labels, creating it on first use.
func (v *GaugeVec) GetMetricWith(labels Labels) (Gauge, error) {
	lvs, err := v.valuesFrom(labels)
	if err != nil {
		return nil, err
	}
	return v.GetMetricWithLabelValues(lvs...)
}

// WithLabelValues is GetMetricWithLabelValues without the error, with the
// same fallback as CounterVec.WithLabelValues.
func (v *GaugeVec) WithLabelValues(lvs ...string) Gauge {
	g, err := v.GetMetricWithLabelValues(lvs...)
	return discardOnError(v.MetricVec, g, err, discardGauge)
}

// With is GetMetricWith without the error, with the same fallback as
// CounterVec.WithLabelValues.
func (v *GaugeVec) With(labels Labels) Gauge {
	g, err := v.GetMetricWith(labels)
	return discardOnError(v.MetricVec, g, err, discardGauge)
}

// HistogramVec is a set of Histograms that share a name and differ by label
// values.
type HistogramVec struct {
	*MetricVec
}

// NewHistogramVec creates a HistogramVec over the given label names.
func NewHistogramVec(opts HistogramOpts, labelNames []string) *HistogramVec {
	d := newDesc(opts.opts(), typeHistogram, labelNames)
	return &HistogramVec{newMetricVec(d, func(labels []labelPair) sampler {
		return newHistogram(d, opts.Buckets, labels)
	})}
}

// GetMetricWithLabelValues returns the Observer for the label values, creating
// it on first use.
func (v *HistogramVec) GetMetricWithLabelValues(lvs ...string) (Observer, error) {
	m, err := v.get(lvs)
	if err != nil {
		return nil, err
	}
	return m.(Observer), nil
}

// GetMetricWith returns the Observer for the labels, creating it on first use.
func (v *HistogramVec) GetMetricWith(labels Labels) (Observer, error) {
	lvs, err := v.valuesFrom(labels)
	if err != nil {
		return nil, err
	}
	return v.GetMetricWithLabelValues(lvs...)
}

// WithLabelValues is GetMetricWithLabelValues without the error, with the
// same fallback as CounterVec.WithLabelValues.
func (v *HistogramVec) WithLabelValues(lvs ...string) Observer {
	o, err := v.GetMetricWithLabelValues(lvs...)
	return discardOnError(v.MetricVec, o, err, discardObserver)
}

// With is GetMetricWith without the error, with the same fallback as
// CounterVec.WithLabelValues.
func (v *HistogramVec) With(labels Labels) Observer {
	o, err := v.GetMetricWith(labels)
	return discardOnError(v.MetricVec, o, err, discardObserver)
}

// SummaryVec is a set of Summaries that share a name and differ by label
// values.
type SummaryVec struct {
	*MetricVec
}

// NewSummaryVec creates a SummaryVec over the given label names.
func NewSummaryVec(opts SummaryOpts, labelNames []string) *SummaryVec {
	d := opts.desc(labelNames)
	return &SummaryVec{newMetricVec(d, func(labels []labelPair) sampler {
		return newSummary(d, opts, labels)
	})}
}

// GetMetricWithLabelValues returns the Observer for the label values, creating
// it on first use.
func (v *SummaryVec) GetMetricWithLabelValues(lvs ...string) (Observer, error) {
	m, err := v.get(lvs)
	if err != nil {
		return nil, err
	}
	return m.(Observer), nil
}

// GetMetricWith returns the Observer for the labels, creating it on first use.
func (v *SummaryVec) GetMetricWith(labels Labels) (Observer, error) {
	lvs, err := v.valuesFrom(labels)
	if err != nil {
		return nil, err
	}
	return v.GetMetricWithLabelValues(lvs...)
}

// WithLabelValues is GetMetricWithLabelValues without the error, with the
// same fallback as CounterVec.WithLabelValues.
func (v *SummaryVec) WithLabelValues(lvs ...string) Observer {
	o, err := v.GetMetricWithLabelValues(lvs...)
	return discardOnError(v.MetricVec, o, err, discardObserver)
}

// With is GetMetricWith without the error, with the same fallback as
// CounterVec.WithLabelValues.
func (v *SummaryVec) With(labels Labels) Observer {
	o, err := v.GetMetricWith(labels)
	return discardOnError(v.MetricVec, o, err, discardObserver)
}

// Shared sinks returned by With and WithLabelValues on a lookup error; they
// are never registered, so nothing written to them is exported.
var (
	discardCounter  Counter  = &CounterMetric{}
	discardGauge    Gauge    = &GaugeMetric{}
	discardObserver Observer = ObserverFunc(func(float64) {})
)

func discardOnError[T any](v *MetricVec, m T, err error, discard T) T {
	if err == nil {
		return m
	}
	// Only the first error is logged: a bad call site usually sits on a hot
	// path and would otherwise flood the log.
	if v.errLogged.CompareAndSwap(false, true) {
		slog.Error("prometheus: metric lookup failed, updates are discarded", "error", err)
	}
	return discard
}

// MetricVec holds the children of a CounterVec, GaugeVec, HistogramVec, or
// SummaryVec.
type MetricVec struct {
	desc
	newChild  func(labels []labelPair) sampler
	errLogged atomic.Bool

	mu       sync.Mutex
	children map[string]vecChild
}

type vecChild struct {
	labels []labelPair
	metric sampler
}

func newMetricVec(d desc, newChild func(labels []labelPair) sampler) *MetricVec {
	return &MetricVec{
		desc:     d,
		newChild: newChild,
		children: make(map[string]vecChild),
	}
}

// childKey is length-prefixed so distinct value lists never share a key.
func childKey(lvs []string) string {
	var key strings.Builder
	for _, value := range lvs {
		key.WriteString(strconv.Itoa(len(value)))
		key.WriteByte(':')
		key.WriteString(value)
	}
	return key.String()
}

func (v *MetricVec) valuesFrom(labels Labels) ([]string, error) {
	if len(labels) != len(v.varLabels) {
		return nil, fmt.Errorf("prometheus: %s: got %d labels, want %d", v.fqName, len(labels), len(v.varLabels))
	}
	lvs := make([]string, len(v.varLabels))
	for i, name := range v.varLabels {
		value, ok := labels[name]
		if !ok {
			return nil, fmt.Errorf("prometheus: %s: missing label %q", v.fqName, name)
		}
		lvs[i] = value
	}
	return lvs, nil
}

func (v *MetricVec) get(lvs []string) (sampler, error) {
	if err := v.checkLabelValues(lvs); err != nil {
		return nil, err
	}
	key := childKey(lvs)

	v.mu.Lock()
	defer v.mu.Unlock()
	if c, ok := v.children[key]; ok {
		return c.metric, nil
	}
	labels := v.labelsFor(lvs)
	c := vecChild{
		labels: labels,
		metric: v.newChild(labels),
	}
	v.children[key] = c
	return c.metric, nil
}

// DeleteLabelValues removes the series for the label values and reports
// whether it existed.
func (v *MetricVec) DeleteLabelValues(lvs ...string) bool {
	if len(lvs) != len(v.varLabels) {
		return false
	}
	key := childKey(lvs)
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.children[key]; !ok {
		return false
	}
	delete(v.children, key)
	return true
}

// Delete removes the series for the labels and reports whether it existed.
func (v *MetricVec) Delete(labels Labels) bool {
	lvs, err := v.valuesFrom(labels)
	if err != nil {
		return false
	}
	return v.DeleteLabelValues(lvs...)
}

// DeletePartialMatch removes every series whose labels include all of the
// given labels and returns how many were removed.
func (v *MetricVec) DeletePartialMatch(labels Labels) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	deleted := 0
	for key, c := range v.children {
		if matchesAll(c.labels, labels) {
			delete(v.children, key)
			deleted++
		}
	}
	return deleted
}

func matchesAll(pairs []labelPair, labels Labels) bool {
	for name, value := range labels {
		i := slices.IndexFunc(pairs, func(p labelPair) bool { return p.name == name })
		if i < 0 || pairs[i].value != value {
			return false
		}
	}
	return true
}

// Reset removes every series.
func (v *MetricVec) Reset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	clear(v.children)
}

func (v *MetricVec) sortedChildren() []vecChild {
	v.mu.Lock()
	children := slices.Collect(maps.Values(v.children))
	v.mu.Unlock()
	slices.SortFunc(children, func(a, b vecChild) int { return slices.CompareFunc(a.labels, b.labels, compareLabelValue) })
	return children
}

// Describe sends the vec's Desc, for forwarding from a custom Collector.
func (v *MetricVec) Describe(ch chan<- *Desc) { ch <- &Desc{d: v.desc} }

// Collect sends every series of the vec, for forwarding from a custom
// Collector.
func (v *MetricVec) Collect(ch chan<- Metric) {
	for _, c := range v.sortedChildren() {
		ch <- c.metric
	}
}

func (v *MetricVec) collect() []metricFamily {
	var samples []sample
	for _, c := range v.sortedChildren() {
		samples = append(samples, c.metric.samples()...)
	}
	return []metricFamily{{desc: v.desc, samples: samples}}
}
