package prometheus

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Labels maps label names to label values.
type Labels map[string]string

// Opts configures a metric. The fully-qualified name is
// Namespace_Subsystem_Name with empty parts skipped; only Name is mandatory.
type Opts struct {
	Namespace string
	Subsystem string
	Name      string
	Help      string
	// Unit is accepted for upstream compatibility; the text format has no unit.
	Unit        string
	ConstLabels Labels
}

// CounterOpts configures a Counter.
type CounterOpts Opts

// GaugeOpts configures a Gauge.
type GaugeOpts Opts

// HistogramOpts configures a Histogram. Empty Buckets uses DefBuckets; a +Inf
// bound is dropped because the +Inf bucket is always emitted.
type HistogramOpts struct {
	Namespace string
	Subsystem string
	Name      string
	Help      string
	// Unit is accepted for upstream compatibility; the text format has no unit.
	Unit        string
	ConstLabels Labels
	Buckets     []float64
}

func (o HistogramOpts) opts() Opts {
	return Opts{
		Namespace:   o.Namespace,
		Subsystem:   o.Subsystem,
		Name:        o.Name,
		Help:        o.Help,
		Unit:        o.Unit,
		ConstLabels: o.ConstLabels,
	}
}

// DefBuckets is the default set of Histogram bucket upper bounds.
var DefBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

// LinearBuckets returns count buckets, width apart, starting at start.
func LinearBuckets(start, width float64, count int) ([]float64, error) {
	if count < 1 {
		return nil, fmt.Errorf("prometheus: LinearBuckets needs a positive count, got %d", count)
	}
	buckets := make([]float64, count)
	for i := range buckets {
		buckets[i] = start + float64(i)*width
	}
	return buckets, nil
}

// ExponentialBuckets returns count buckets, the first at start and each next
// one factor times the previous.
func ExponentialBuckets(start, factor float64, count int) ([]float64, error) {
	switch {
	case count < 1:
		return nil, fmt.Errorf("prometheus: ExponentialBuckets needs a positive count, got %d", count)
	case start <= 0:
		return nil, fmt.Errorf("prometheus: ExponentialBuckets needs a positive start, got %v", start)
	case factor <= 1:
		return nil, fmt.Errorf("prometheus: ExponentialBuckets needs a factor greater than 1, got %v", factor)
	}
	buckets := make([]float64, count)
	for i := range buckets {
		buckets[i] = start
		start *= factor
	}
	return buckets, nil
}

// ExponentialBucketsRange returns count exponentially growing buckets from
// minBucket to maxBucket.
func ExponentialBucketsRange(minBucket, maxBucket float64, count int) ([]float64, error) {
	switch {
	case count < 1:
		return nil, fmt.Errorf("prometheus: ExponentialBucketsRange needs a positive count, got %d", count)
	case minBucket <= 0:
		return nil, fmt.Errorf("prometheus: ExponentialBucketsRange needs a positive minBucket, got %v", minBucket)
	case maxBucket <= minBucket:
		return nil, fmt.Errorf("prometheus: ExponentialBucketsRange needs maxBucket greater than minBucket, got %v <= %v", maxBucket, minBucket)
	}
	growth := math.Pow(maxBucket/minBucket, 1/float64(count-1))
	buckets := make([]float64, count)
	for i := range buckets {
		buckets[i] = minBucket * math.Pow(growth, float64(i))
	}
	return buckets, nil
}

// BuildFQName joins the non-empty components with "_"; an empty name yields "".
func BuildFQName(namespace, subsystem, name string) string {
	if name == "" {
		return ""
	}
	parts := make([]string, 0, 3)
	for _, p := range []string{namespace, subsystem, name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "_")
}

type metricType string

const (
	typeCounter   metricType = "counter"
	typeGauge     metricType = "gauge"
	typeHistogram metricType = "histogram"
	typeSummary   metricType = "summary"
	typeUntyped   metricType = "untyped"
)

// desc is the static description of one metric family, validated on Register.
type desc struct {
	fqName      string
	help        string
	typ         metricType
	constLabels []labelPair
	varLabels   []string
	// optsErr is an invalid option found by a constructor that cannot
	// return an error; Register reports it.
	optsErr error
}

func newDesc(opts Opts, typ metricType, varLabels []string) desc {
	return desc{
		fqName:      BuildFQName(opts.Namespace, opts.Subsystem, opts.Name),
		help:        opts.Help,
		typ:         typ,
		constLabels: sortedLabels(opts.ConstLabels),
		varLabels:   slices.Clone(varLabels),
	}
}

func (d desc) describe() []desc { return []desc{d} }

// seriesNames lists every series name the family emits, so registering a
// metric named like another histogram's _count series is caught.
func (d desc) seriesNames() []string {
	switch d.typ {
	case typeHistogram:
		return []string{
			d.fqName,
			fmt.Sprintf("%s_bucket", d.fqName),
			fmt.Sprintf("%s_sum", d.fqName),
			fmt.Sprintf("%s_count", d.fqName),
		}
	case typeSummary:
		return []string{
			d.fqName,
			fmt.Sprintf("%s_sum", d.fqName),
			fmt.Sprintf("%s_count", d.fqName),
		}
	default:
		return []string{d.fqName}
	}
}

// validate enforces the text exposition name rules; an invalid or duplicate
// name makes Prometheus reject the whole scrape.
func (d desc) validate() error {
	if d.optsErr != nil {
		return d.optsErr
	}
	if !validName(d.fqName, true) {
		return fmt.Errorf("prometheus: invalid metric name %q", d.fqName)
	}
	names := slices.Clone(d.varLabels)
	for _, l := range d.constLabels {
		if !utf8.ValidString(l.value) {
			return fmt.Errorf("prometheus: %s: label %s: value %q is not valid UTF-8", d.fqName, l.name, l.value)
		}
		names = append(names, l.name)
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !validName(name, false) || strings.HasPrefix(name, "__") {
			return fmt.Errorf("prometheus: %s: invalid label name %q", d.fqName, name)
		}
		if d.typ == typeHistogram && name == "le" {
			return fmt.Errorf("prometheus: %s: label name \"le\" is reserved for histograms", d.fqName)
		}
		if d.typ == typeSummary && name == "quantile" {
			return fmt.Errorf("prometheus: %s: label name \"quantile\" is reserved for summaries", d.fqName)
		}
		if _, dup := seen[name]; dup {
			return fmt.Errorf("prometheus: %s: duplicate label name %q", d.fqName, name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func (d desc) checkLabelValues(lvs []string) error {
	if len(lvs) != len(d.varLabels) {
		return fmt.Errorf("prometheus: %s: got %d label values, want %d", d.fqName, len(lvs), len(d.varLabels))
	}
	for i, value := range lvs {
		if !utf8.ValidString(value) {
			return fmt.Errorf("prometheus: %s: label %s: value %q is not valid UTF-8", d.fqName, d.varLabels[i], value)
		}
	}
	return nil
}

// labelsFor merges the const labels with lvs, which checkLabelValues accepted.
func (d desc) labelsFor(lvs []string) []labelPair {
	pairs := make([]labelPair, len(lvs))
	for i, name := range d.varLabels {
		pairs[i] = labelPair{name: name, value: lvs[i]}
	}
	return mergeLabels(d.constLabels, pairs...)
}

// validName reports whether s matches [a-zA-Z_][a-zA-Z0-9_]*, with ':' also
// allowed when colon is set (metric names).
func validName(s string, colon bool) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		switch {
		case c == '_', 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		case c == ':' && colon:
		case '0' <= c && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

type sample struct {
	name      string
	labels    []labelPair
	value     float64
	timestamp time.Time // zero means none
}

type labelPair struct {
	name  string
	value string
}

type metricFamily struct {
	desc
	samples []sample
}

// collector is what a Registry gathers from.
type collector interface {
	describe() []desc
	collect() []metricFamily
}

type sampler interface {
	Metric
	samples() []sample
}

// Counter is a monotonically increasing value.
type Counter interface {
	Metric
	Collector
	Inc()
	Add(float64)
}

// CounterMetric is the Counter implementation.
type CounterMetric struct {
	desc
	bits    atomic.Uint64 // float64 bits of the fractional additions
	intPart atomic.Uint64
	labels  []labelPair
}

// NewCounter creates a Counter.
func NewCounter(opts CounterOpts) Counter {
	d := newDesc(Opts(opts), typeCounter, nil)
	return &CounterMetric{
		desc:   d,
		labels: d.constLabels,
	}
}

func (c *CounterMetric) Inc() { c.intPart.Add(1) }

// Add ignores a negative v: a counter never decreases. Whole numbers take a
// plain atomic add instead of the float compare-and-swap loop.
func (c *CounterMetric) Add(v float64) {
	if v < 0 {
		return
	}
	if i := uint64(v); float64(i) == v {
		c.intPart.Add(i)
		return
	}
	addFloat(&c.bits, v)
}

func (c *CounterMetric) samples() []sample {
	return []sample{{
		name:   c.fqName,
		labels: c.labels,
		value:  math.Float64frombits(c.bits.Load()) + float64(c.intPart.Load()),
	}}
}

// Describe sends the counter's Desc, for forwarding from a custom Collector.
func (c *CounterMetric) Describe(ch chan<- *Desc) { ch <- &Desc{d: c.desc} }

// Collect sends the counter itself, for forwarding from a custom Collector.
func (c *CounterMetric) Collect(ch chan<- Metric) { ch <- c }

func (c *CounterMetric) expose() (desc, []sample) { return c.desc, c.samples() }

func (c *CounterMetric) collect() []metricFamily {
	return []metricFamily{{desc: c.desc, samples: c.samples()}}
}

// Gauge is a value that can go up or down.
type Gauge interface {
	Metric
	Collector
	Set(float64)
	Inc()
	Dec()
	Add(float64)
	Sub(float64)
	SetToCurrentTime()
}

// GaugeMetric is the Gauge implementation.
type GaugeMetric struct {
	desc
	bits   atomic.Uint64
	labels []labelPair
}

// NewGauge creates a Gauge.
func NewGauge(opts GaugeOpts) Gauge {
	d := newDesc(Opts(opts), typeGauge, nil)
	return &GaugeMetric{
		desc:   d,
		labels: d.constLabels,
	}
}

func (g *GaugeMetric) Set(v float64) { g.bits.Store(math.Float64bits(v)) }
func (g *GaugeMetric) Inc()          { g.Add(1) }
func (g *GaugeMetric) Dec()          { g.Add(-1) }
func (g *GaugeMetric) Add(v float64) { addFloat(&g.bits, v) }
func (g *GaugeMetric) Sub(v float64) { g.Add(-v) }

// SetToCurrentTime sets the gauge to the current Unix time in seconds.
func (g *GaugeMetric) SetToCurrentTime() { g.Set(float64(time.Now().UnixNano()) / 1e9) }

func (g *GaugeMetric) samples() []sample {
	return []sample{{
		name:   g.fqName,
		labels: g.labels,
		value:  math.Float64frombits(g.bits.Load()),
	}}
}

// Describe sends the gauge's Desc, for forwarding from a custom Collector.
func (g *GaugeMetric) Describe(ch chan<- *Desc) { ch <- &Desc{d: g.desc} }

// Collect sends the gauge itself, for forwarding from a custom Collector.
func (g *GaugeMetric) Collect(ch chan<- Metric) { ch <- g }

func (g *GaugeMetric) expose() (desc, []sample) { return g.desc, g.samples() }

func (g *GaugeMetric) collect() []metricFamily {
	return []metricFamily{{desc: g.desc, samples: g.samples()}}
}

func addFloat(bits *atomic.Uint64, v float64) {
	for {
		old := bits.Load()
		if bits.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+v)) {
			return
		}
	}
}

// CounterFunc is a counter whose value is read from a function at scrape time.
type CounterFunc interface {
	collector
}

// GaugeFunc is a gauge whose value is read from a function at scrape time.
type GaugeFunc interface {
	collector
}

type valueFunc struct {
	desc
	fn func() float64
}

// NewCounterFunc creates a CounterFunc; fn must be safe for concurrent use and
// must never return a decreasing value.
func NewCounterFunc(opts CounterOpts, fn func() float64) CounterFunc {
	return &valueFunc{
		desc: newDesc(Opts(opts), typeCounter, nil),
		fn:   fn,
	}
}

// NewGaugeFunc creates a GaugeFunc; fn must be safe for concurrent use.
func NewGaugeFunc(opts GaugeOpts, fn func() float64) GaugeFunc {
	return &valueFunc{
		desc: newDesc(Opts(opts), typeGauge, nil),
		fn:   fn,
	}
}

func (v *valueFunc) collect() []metricFamily {
	return []metricFamily{{
		desc: v.desc,
		samples: []sample{{
			name:   v.fqName,
			labels: v.constLabels,
			value:  v.fn(),
		}},
	}}
}

// Observer records observations.
type Observer interface {
	Observe(float64)
}

// ObserverFunc adapts a function to an Observer.
type ObserverFunc func(float64)

// Observe calls f(v).
func (f ObserverFunc) Observe(v float64) { f(v) }

// Histogram samples observations into cumulative buckets.
type Histogram interface {
	Metric
	Collector
	Observe(float64)
}

// HistogramMetric is the Histogram implementation.
type HistogramMetric struct {
	desc
	bounds       []float64
	bucketLabels [][]labelPair
	labels       []labelPair
	bucketName   string
	sumName      string
	countName    string

	// Per-bucket, not cumulative, so Observe touches one counter; the last
	// entry holds observations above every bound.
	counts  []atomic.Uint64
	sumBits atomic.Uint64
}

// NewHistogram creates a Histogram.
func NewHistogram(opts HistogramOpts) Histogram {
	d := newDesc(opts.opts(), typeHistogram, nil)
	return newHistogram(d, opts.Buckets, d.constLabels)
}

func newHistogram(d desc, buckets []float64, labels []labelPair) *HistogramMetric {
	if len(buckets) == 0 {
		buckets = DefBuckets
	}
	bounds := slices.Clone(buckets)
	slices.Sort(bounds)
	bounds = slices.Compact(bounds)
	bounds = slices.DeleteFunc(bounds, func(b float64) bool { return math.IsInf(b, 1) })

	bucketLabels := make([][]labelPair, 0, len(bounds)+1)
	for _, b := range bounds {
		bucketLabels = append(bucketLabels, mergeLabels(labels, labelPair{name: "le", value: formatFloat(b)}))
	}
	bucketLabels = append(bucketLabels, mergeLabels(labels, labelPair{name: "le", value: "+Inf"}))

	return &HistogramMetric{
		desc:         d,
		bounds:       bounds,
		bucketLabels: bucketLabels,
		labels:       labels,
		bucketName:   fmt.Sprintf("%s_bucket", d.fqName),
		sumName:      fmt.Sprintf("%s_sum", d.fqName),
		countName:    fmt.Sprintf("%s_count", d.fqName),
		counts:       make([]atomic.Uint64, len(bounds)+1),
	}
}

// Observe is lock-free. NaN lands in the +Inf bucket because it compares
// false against every bound.
func (h *HistogramMetric) Observe(v float64) {
	h.counts[sort.SearchFloat64s(h.bounds, v)].Add(1)
	addFloat(&h.sumBits, v)
}

func (h *HistogramMetric) samples() []sample {
	out := make([]sample, 0, len(h.counts)+2)
	var cumulative uint64
	for i := range h.counts {
		cumulative += h.counts[i].Load()
		out = append(out, sample{
			name:   h.bucketName,
			labels: h.bucketLabels[i],
			value:  float64(cumulative),
		})
	}
	out = append(out, sample{
		name:   h.sumName,
		labels: h.labels,
		value:  math.Float64frombits(h.sumBits.Load()),
	})
	return append(out, sample{
		name:   h.countName,
		labels: h.labels,
		value:  float64(cumulative),
	})
}

// Describe sends the histogram's Desc, for forwarding from a custom Collector.
func (h *HistogramMetric) Describe(ch chan<- *Desc) { ch <- &Desc{d: h.desc} }

// Collect sends the histogram itself, for forwarding from a custom Collector.
func (h *HistogramMetric) Collect(ch chan<- Metric) { ch <- h }

func (h *HistogramMetric) expose() (desc, []sample) { return h.desc, h.samples() }

func (h *HistogramMetric) collect() []metricFamily {
	return []metricFamily{{desc: h.desc, samples: h.samples()}}
}

func compareLabels(a, b labelPair) int { return strings.Compare(a.name, b.name) }

// compareLabelValue orders name-sorted label sets by value when used with
// slices.CompareFunc.
func compareLabelValue(a, b labelPair) int { return strings.Compare(a.value, b.value) }

func sortedLabels(m map[string]string) []labelPair {
	pairs := make([]labelPair, 0, len(m))
	for name, value := range m {
		pairs = append(pairs, labelPair{name: name, value: value})
	}
	slices.SortFunc(pairs, compareLabels)
	return pairs
}

func mergeLabels(base []labelPair, extra ...labelPair) []labelPair {
	out := slices.Concat(base, extra)
	slices.SortFunc(out, compareLabels)
	return out
}
