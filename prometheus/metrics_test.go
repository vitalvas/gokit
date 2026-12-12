package prometheus

import (
	"math"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func render(t *testing.T, metrics ...any) string {
	t.Helper()
	r := NewRegistry()
	for _, m := range metrics {
		require.NoError(t, r.Register(m))
	}
	var b strings.Builder
	require.NoError(t, r.Write(&b))
	return b.String()
}

func TestBuildFQName(t *testing.T) {
	assert.Equal(t, "ns_sub_name", BuildFQName("ns", "sub", "name"))
	assert.Equal(t, "ns_name", BuildFQName("ns", "", "name"))
	assert.Equal(t, "name", BuildFQName("", "", "name"))
	assert.Empty(t, BuildFQName("ns", "sub", ""))
}

func TestBuckets(t *testing.T) {
	t.Run("linear", func(t *testing.T) {
		b, err := LinearBuckets(1, 0.5, 3)
		require.NoError(t, err)
		assert.Equal(t, []float64{1, 1.5, 2}, b)
		_, err = LinearBuckets(1, 1, 0)
		require.Error(t, err)
	})
	t.Run("exponential", func(t *testing.T) {
		b, err := ExponentialBuckets(1, 2, 4)
		require.NoError(t, err)
		assert.Equal(t, []float64{1, 2, 4, 8}, b)
		for _, args := range [][3]float64{{1, 2, 0}, {0, 2, 1}, {1, 1, 1}} {
			_, err = ExponentialBuckets(args[0], args[1], int(args[2]))
			require.Error(t, err, args)
		}
	})
	t.Run("exponential range", func(t *testing.T) {
		b, err := ExponentialBucketsRange(1, 100, 3)
		require.NoError(t, err)
		assert.InDeltaSlice(t, []float64{1, 10, 100}, b, 1e-9)
		b, err = ExponentialBucketsRange(1, 100, 1)
		require.NoError(t, err)
		assert.Equal(t, []float64{1}, b)
		for _, args := range [][3]float64{{1, 100, 0}, {0, 100, 2}, {5, 5, 2}} {
			_, err = ExponentialBucketsRange(args[0], args[1], int(args[2]))
			require.Error(t, err, args)
		}
	})
}

func TestValueFuncs(t *testing.T) {
	value := 3.0
	counter := NewCounterFunc(CounterOpts{Name: "cf", ConstLabels: Labels{"a": "x"}}, func() float64 { return value })
	gauge := NewGaugeFunc(GaugeOpts{Name: "gf"}, func() float64 { return -value })
	value = 7
	out := render(t, counter, gauge)
	assert.Contains(t, out, "# TYPE cf counter\ncf{a=\"x\"} 7\n")
	assert.Contains(t, out, "# TYPE gf gauge\ngf -7\n")
}

func TestObserverFunc(t *testing.T) {
	var got float64
	ObserverFunc(func(v float64) { got = v }).Observe(2.5)
	assert.Equal(t, 2.5, got)
}

func TestCounter(t *testing.T) {
	t.Run("inc and add", func(t *testing.T) {
		c := NewCounter(CounterOpts{Name: "reqs_total", Help: "total requests"})
		c.Inc()
		c.Add(4)
		assert.Equal(t, "# HELP reqs_total total requests\n# TYPE reqs_total counter\nreqs_total 5\n", render(t, c))
	})
	t.Run("whole and fractional adds combine", func(t *testing.T) {
		c := NewCounter(CounterOpts{Name: "x"})
		c.Inc()
		c.Add(0.5)
		c.Add(2)
		c.Add(0.25)
		assert.Contains(t, render(t, c), "x 3.75\n")
	})
	t.Run("concurrent increments", func(t *testing.T) {
		c := NewCounter(CounterOpts{Name: "x"})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 1000 {
					c.Inc()
					c.Add(0.5)
				}
			})
		}
		wg.Wait()
		assert.Contains(t, render(t, c), "x 12000\n")
	})
	t.Run("negative add is ignored", func(t *testing.T) {
		c := NewCounter(CounterOpts{Name: "x"})
		c.Add(2)
		c.Add(-1)
		assert.Contains(t, render(t, c), "x 2\n")
	})
	t.Run("const labels sorted by name", func(t *testing.T) {
		c := NewCounter(CounterOpts{Name: "c", ConstLabels: map[string]string{"job": "k", "instance": "a"}})
		c.Inc()
		assert.Contains(t, render(t, c), `c{instance="a",job="k"} 1`)
	})
}

func TestGauge(t *testing.T) {
	g := NewGauge(GaugeOpts{Name: "inflight", Help: "in flight"})
	g.Set(10)
	g.Inc()
	g.Dec()
	g.Add(5)
	g.Sub(2)
	out := render(t, g)
	assert.Contains(t, out, "# TYPE inflight gauge\n")
	assert.Contains(t, out, "inflight 13\n")

	t.Run("set to current time", func(t *testing.T) {
		g := NewGauge(GaugeOpts{Name: "ts"})
		before := float64(time.Now().Unix())
		g.SetToCurrentTime()
		v := metricValue(t, render(t, g), "ts")
		assert.GreaterOrEqual(t, v, before)
		assert.LessOrEqual(t, v, float64(time.Now().Unix()+1))
	})
}

func TestHistogram(t *testing.T) {
	t.Run("buckets in ascending order", func(t *testing.T) {
		h := NewHistogram(HistogramOpts{Name: "dur_seconds", Buckets: []float64{10, 1, 2.5}})
		h.Observe(0.5)
		h.Observe(3)
		h.Observe(20)
		want := strings.Join([]string{
			"# TYPE dur_seconds histogram",
			`dur_seconds_bucket{le="1"} 1`,
			`dur_seconds_bucket{le="2.5"} 1`,
			`dur_seconds_bucket{le="10"} 2`,
			`dur_seconds_bucket{le="+Inf"} 3`,
			"dur_seconds_sum 23.5",
			"dur_seconds_count 3",
			"",
		}, "\n")
		assert.Equal(t, want, render(t, h))
	})
	t.Run("bound value and NaN placement", func(t *testing.T) {
		h := NewHistogram(HistogramOpts{Name: "h", Buckets: []float64{1, 2}})
		h.Observe(1)
		h.Observe(math.NaN())
		out := render(t, h)
		assert.Contains(t, out, `h_bucket{le="1"} 1`)
		assert.Contains(t, out, `h_bucket{le="2"} 1`)
		assert.Contains(t, out, `h_bucket{le="+Inf"} 2`)
		assert.Contains(t, out, "h_count 2\n")
	})
	t.Run("concurrent observations", func(t *testing.T) {
		h := NewHistogram(HistogramOpts{Name: "h", Buckets: []float64{1}})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for i := range 1000 {
					h.Observe(float64(i % 2))
				}
			})
		}
		wg.Wait()
		out := render(t, h)
		assert.Contains(t, out, `h_bucket{le="1"} 8000`)
		assert.Contains(t, out, "h_sum 4000\n")
		assert.Contains(t, out, "h_count 8000\n")
	})
	t.Run("user +Inf and duplicate bounds are dropped", func(t *testing.T) {
		h := NewHistogram(HistogramOpts{Name: "h", Buckets: []float64{1, 1, math.Inf(1)}})
		h.Observe(3)
		out := render(t, h)
		assert.Equal(t, 1, strings.Count(out, `le="+Inf"`))
		assert.Equal(t, 1, strings.Count(out, `le="1"`))
	})
	t.Run("default buckets", func(t *testing.T) {
		h := NewHistogram(HistogramOpts{Name: "d"})
		h.Observe(0.003)
		out := render(t, h)
		assert.Contains(t, out, `d_bucket{le="0.005"} 1`)
		assert.Equal(t, len(DefBuckets)+1, strings.Count(out, "d_bucket"))
	})
	t.Run("const labels on every series", func(t *testing.T) {
		h := NewHistogram(HistogramOpts{Name: "h", Buckets: []float64{1}, ConstLabels: map[string]string{"a": "x"}})
		h.Observe(1)
		out := render(t, h)
		assert.Contains(t, out, `h_bucket{a="x",le="1"} 1`)
		assert.Contains(t, out, `h_sum{a="x"} 1`)
		assert.Contains(t, out, `h_count{a="x"} 1`)
	})
}

func TestDescValidate(t *testing.T) {
	tests := []struct {
		name   string
		metric any
		errMsg string
	}{
		{"valid with colon", NewCounter(CounterOpts{Name: "ns:requests_total"}), ""},
		{"invalid metric name", NewGauge(GaugeOpts{Name: "bad-name"}), "invalid metric name"},
		{"metric name starts with digit", NewGauge(GaugeOpts{Name: "1abc"}), "invalid metric name"},
		{"empty metric name", NewGauge(GaugeOpts{}), "invalid metric name"},
		{"invalid const label", NewGauge(GaugeOpts{Name: "g", ConstLabels: map[string]string{"bad-label": "v"}}), "invalid label name"},
		{"colon in label", NewGaugeVec(GaugeOpts{Name: "g"}, []string{"a:b"}), "invalid label name"},
		{"reserved label prefix", NewCounterVec(CounterOpts{Name: "c"}, []string{"__name"}), "invalid label name"},
		{"duplicate const and var label", NewCounterVec(CounterOpts{Name: "c", ConstLabels: map[string]string{"x": "a"}}, []string{"x"}), "duplicate label name"},
		{"histogram var le", NewHistogramVec(HistogramOpts{Name: "h"}, []string{"le"}), "reserved"},
		{"histogram const le", NewHistogram(HistogramOpts{Name: "h", ConstLabels: map[string]string{"le": "1"}}), "reserved"},
		{"le allowed outside histograms", NewGaugeVec(GaugeOpts{Name: "g"}, []string{"le"}), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := NewRegistry().Register(tt.metric)
			if tt.errMsg == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.errMsg)
		})
	}
}

func BenchmarkCounterAdd(b *testing.B) {
	c := NewCounter(CounterOpts{Name: "c"})
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.Add(1)
		}
	})
}

func BenchmarkHistogramObserve(b *testing.B) {
	h := NewHistogram(HistogramOpts{Name: "h"})
	b.ReportAllocs()
	for i := range b.N {
		h.Observe(float64(i%100) / 10)
	}
}

func FuzzValidName(f *testing.F) {
	metricRe := regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelRe := regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	for _, seed := range []string{"", "a", "a:b", "1a", "_x9", "bad-name", "\xff"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		assert.Equal(t, metricRe.MatchString(s), validName(s, true))
		assert.Equal(t, labelRe.MatchString(s), validName(s, false))
	})
}
