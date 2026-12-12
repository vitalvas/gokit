package prometheus

import (
	"cmp"
	"fmt"
	"iter"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"go.vitalvas.com/gokit/tdigest"
)

const (
	// DefMaxAge is the default sliding window of a Summary's quantiles.
	DefMaxAge time.Duration = 10 * time.Minute
	// DefAgeBuckets is the default number of buckets the window rotates through.
	DefAgeBuckets uint32 = 5
	// DefBufCap is accepted for upstream compatibility; see SummaryOpts.BufCap.
	DefBufCap uint32 = 500
)

// summaryCompression is the t-digest size/accuracy trade-off per age bucket.
const summaryCompression float64 = 100

// SummaryOpts configures a Summary. Objectives lists the quantiles to report
// (the map values, the allowed error, are accepted for upstream compatibility;
// quantiles are estimated with a t-digest). Without Objectives only _sum and
// _count are exposed. Quantiles cover the last MaxAge, rotated in AgeBuckets
// steps; _sum and _count cover the whole lifetime.
type SummaryOpts struct {
	Namespace string
	Subsystem string
	Name      string
	Help      string
	// Unit is accepted for upstream compatibility; the text format has no unit.
	Unit        string
	ConstLabels Labels
	Objectives  map[float64]float64
	MaxAge      time.Duration
	AgeBuckets  uint32
	// BufCap is accepted for upstream compatibility; observations go straight
	// into the t-digests without a buffer.
	BufCap uint32
}

func (o SummaryOpts) desc(varLabels []string) desc {
	d := newDesc(Opts{
		Namespace:   o.Namespace,
		Subsystem:   o.Subsystem,
		Name:        o.Name,
		Help:        o.Help,
		Unit:        o.Unit,
		ConstLabels: o.ConstLabels,
	}, typeSummary, varLabels)
	if o.MaxAge < 0 {
		d.optsErr = fmt.Errorf("prometheus: %s: illegal max age MaxAge=%v", d.fqName, o.MaxAge)
	}
	if err := checkQuantiles(d.fqName, maps.Keys(o.Objectives)); err != nil {
		d.optsErr = err
	}
	return d
}

func checkQuantiles(fqName string, quantiles iter.Seq[float64]) error {
	for q := range quantiles {
		if !(q >= 0 && q <= 1) {
			return fmt.Errorf("prometheus: %s: quantile %v is outside [0, 1]", fqName, q)
		}
	}
	return nil
}

// Summary reports quantiles of observations over a sliding window, plus their
// sum and count.
type Summary interface {
	Metric
	Collector
	Observe(float64)
}

// SummaryMetric is the Summary implementation.
type SummaryMetric struct {
	desc
	labels         []labelPair
	quantiles      []float64
	quantileLabels [][]labelPair
	streamDuration time.Duration
	now            func() time.Time

	mu sync.Mutex
	// Every observation goes into every stream; the head stream is the
	// oldest, covering about MaxAge, and is reset when it expires.
	streams     []*tdigest.TDigest
	head        int
	headExpires time.Time
	sum         float64
	count       uint64
}

// NewSummary creates a Summary. Invalid options are reported by Register.
func NewSummary(opts SummaryOpts) Summary {
	d := opts.desc(nil)
	return newSummary(d, opts, d.constLabels)
}

func newSummary(d desc, opts SummaryOpts, labels []labelPair) *SummaryMetric {
	maxAge := opts.MaxAge
	if maxAge <= 0 {
		maxAge = DefMaxAge
	}
	ageBuckets := cmp.Or(opts.AgeBuckets, DefAgeBuckets)
	quantiles := slices.Sorted(maps.Keys(opts.Objectives))

	s := &SummaryMetric{
		desc:           d,
		labels:         labels,
		quantiles:      quantiles,
		quantileLabels: make([][]labelPair, len(quantiles)),
		streamDuration: maxAge / time.Duration(ageBuckets),
		now:            time.Now,
	}
	for i, q := range quantiles {
		s.quantileLabels[i] = mergeLabels(labels, labelPair{name: "quantile", value: formatFloat(q)})
	}
	if len(quantiles) > 0 {
		s.streams = make([]*tdigest.TDigest, ageBuckets)
		for i := range s.streams {
			s.streams[i] = tdigest.New(summaryCompression)
		}
	}
	s.headExpires = s.now().Add(s.streamDuration)
	return s
}

// Observe records v. NaN counts toward _sum and _count but is kept out of the
// quantile estimate.
func (s *SummaryMetric) Observe(v float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rotate()
	if !math.IsNaN(v) {
		for _, st := range s.streams {
			st.Add(v)
		}
	}
	s.sum += v
	s.count++
}

func (s *SummaryMetric) rotate() {
	if len(s.streams) == 0 {
		return
	}
	now := s.now()
	for !now.Before(s.headExpires) {
		s.streams[s.head].Reset()
		s.head = (s.head + 1) % len(s.streams)
		s.headExpires = s.headExpires.Add(s.streamDuration)
	}
}

// samples reports NaN for every quantile while the window holds no
// observation, as upstream does.
func (s *SummaryMetric) samples() []sample {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rotate()
	out := make([]sample, 0, len(s.quantiles)+2)
	for i, q := range s.quantiles {
		out = append(out, sample{
			name:   s.fqName,
			labels: s.quantileLabels[i],
			value:  s.streams[s.head].Quantile(q),
		})
	}
	return append(out, summaryTotals(s.desc, s.labels, s.sum, s.count)...)
}

func summaryTotals(d desc, labels []labelPair, sum float64, count uint64) []sample {
	return []sample{
		{
			name:   fmt.Sprintf("%s_sum", d.fqName),
			labels: labels,
			value:  sum,
		},
		{
			name:   fmt.Sprintf("%s_count", d.fqName),
			labels: labels,
			value:  float64(count),
		},
	}
}

// Describe sends the summary's Desc, for forwarding from a custom Collector.
func (s *SummaryMetric) Describe(ch chan<- *Desc) { ch <- &Desc{d: s.desc} }

// Collect sends the summary itself, for forwarding from a custom Collector.
func (s *SummaryMetric) Collect(ch chan<- Metric) { ch <- s }

func (s *SummaryMetric) expose() (desc, []sample) { return s.desc, s.samples() }

func (s *SummaryMetric) collect() []metricFamily {
	return []metricFamily{{desc: s.desc, samples: s.samples()}}
}

// NewConstSummary creates a summary with fixed values, typically built fresh in
// Collector.Collect. quantiles maps each quantile to its value.
func NewConstSummary(d *Desc, count uint64, sum float64, quantiles map[float64]float64, labelValues ...string) (Metric, error) {
	md := d.d
	md.typ = typeSummary
	if err := md.validate(); err != nil {
		return nil, err
	}
	if err := checkQuantiles(md.fqName, maps.Keys(quantiles)); err != nil {
		return nil, err
	}
	if err := md.checkLabelValues(labelValues); err != nil {
		return nil, err
	}
	labels := md.labelsFor(labelValues)
	samples := make([]sample, 0, len(quantiles)+2)
	for _, q := range slices.Sorted(maps.Keys(quantiles)) {
		samples = append(samples, sample{
			name:   md.fqName,
			labels: mergeLabels(labels, labelPair{name: "quantile", value: formatFloat(q)}),
			value:  quantiles[q],
		})
	}
	return &constMetric{
		d:       md,
		samples: append(samples, summaryTotals(md, labels, sum, count)...),
	}, nil
}
