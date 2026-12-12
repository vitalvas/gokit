package prometheus

import (
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClock pins a SummaryMetric to a controllable time.
func fakeClock(s *SummaryMetric, start time.Time) *time.Time {
	now := start
	s.now = func() time.Time { return now }
	s.headExpires = now.Add(s.streamDuration)
	return &now
}

func TestSummary(t *testing.T) {
	t.Run("no objectives exposes sum and count only", func(t *testing.T) {
		s := NewSummary(SummaryOpts{Name: "s", Help: "help"})
		s.Observe(1.5)
		s.Observe(2)
		assert.Equal(t, "# HELP s help\n# TYPE s summary\ns_sum 3.5\ns_count 2\n", render(t, s))
	})
	t.Run("quantiles in ascending order with const labels", func(t *testing.T) {
		s := NewSummary(SummaryOpts{
			Name:        "latency",
			ConstLabels: Labels{"app": "x"},
			Objectives:  map[float64]float64{0.99: 0.001, 0.5: 0.05, 0.9: 0.01},
		})
		for i := 1; i <= 1000; i++ {
			s.Observe(float64(i))
		}
		out := render(t, s)
		assert.InDelta(t, 500, metricValue(t, out, `latency{app="x",quantile="0.5"}`), 10)
		assert.InDelta(t, 900, metricValue(t, out, `latency{app="x",quantile="0.9"}`), 10)
		assert.InDelta(t, 990, metricValue(t, out, `latency{app="x",quantile="0.99"}`), 5)
		assert.Less(t, strings.Index(out, `quantile="0.5"`), strings.Index(out, `quantile="0.9"`))
		assert.Less(t, strings.Index(out, `quantile="0.9"`), strings.Index(out, `quantile="0.99"`))
		assert.Contains(t, out, "latency_sum{app=\"x\"} 500500\n")
		assert.Contains(t, out, "latency_count{app=\"x\"} 1000\n")
	})
	t.Run("empty window reports NaN", func(t *testing.T) {
		s := NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{0.5: 0.05}})
		assert.Contains(t, render(t, s), "s{quantile=\"0.5\"} NaN\n")
	})
	t.Run("NaN observation counts but stays out of quantiles", func(t *testing.T) {
		s := NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{0.5: 0.05}})
		s.Observe(4)
		s.Observe(math.NaN())
		out := render(t, s)
		assert.Contains(t, out, "s{quantile=\"0.5\"} 4\n")
		assert.Contains(t, out, "s_count 2\n")
	})
}

func TestSummaryWindow(t *testing.T) {
	s := NewSummary(SummaryOpts{
		Name:       "s",
		Objectives: map[float64]float64{0.5: 0.05},
		MaxAge:     10 * time.Second,
		AgeBuckets: 2,
	}).(*SummaryMetric)
	now := fakeClock(s, time.Unix(1000, 0))

	s.Observe(100)
	*now = now.Add(5 * time.Second)
	assert.Contains(t, render(t, s), "s{quantile=\"0.5\"} 100\n", "still inside MaxAge")

	*now = now.Add(5 * time.Second)
	out := render(t, s)
	assert.Contains(t, out, "s{quantile=\"0.5\"} NaN\n", "aged out after MaxAge")
	assert.Contains(t, out, "s_count 1\n", "count covers the whole lifetime")

	*now = now.Add(time.Hour)
	s.Observe(7)
	assert.Contains(t, render(t, s), "s{quantile=\"0.5\"} 7\n", "long idle gap catches up")
}

func TestSummaryValidation(t *testing.T) {
	for name, tc := range map[string]struct {
		metric any
		errMsg string
	}{
		"negative max age":         {NewSummary(SummaryOpts{Name: "s", MaxAge: -time.Second}), "illegal max age"},
		"objective above one":      {NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{1.5: 0.1}}), "outside [0, 1]"},
		"objective NaN":            {NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{math.NaN(): 0.1}}), "outside [0, 1]"},
		"const quantile label":     {NewSummary(SummaryOpts{Name: "s", ConstLabels: Labels{"quantile": "x"}}), "reserved for summaries"},
		"variable quantile label":  {NewSummaryVec(SummaryOpts{Name: "s"}, []string{"quantile"}), "reserved for summaries"},
		"series collides with sum": {NewCounter(CounterOpts{Name: "taken_sum"}), "duplicate"},
	} {
		t.Run(name, func(t *testing.T) {
			r := NewRegistry()
			require.NoError(t, r.Register(NewSummary(SummaryOpts{Name: "taken"})))
			require.ErrorContains(t, r.Register(tc.metric), tc.errMsg)
		})
	}
}

func TestSummaryVec(t *testing.T) {
	logs := captureLog(t)
	v := NewSummaryVec(SummaryOpts{Name: "s", Objectives: map[float64]float64{0.5: 0.05}}, []string{"path"})

	o, err := v.GetMetricWithLabelValues("/a")
	require.NoError(t, err)
	o.Observe(1)
	o, err = v.GetMetricWith(Labels{"path": "/b"})
	require.NoError(t, err)
	o.Observe(2)
	v.WithLabelValues("/a").Observe(3)
	v.With(Labels{"path": "/b"}).Observe(4)

	_, err = v.GetMetricWithLabelValues()
	require.Error(t, err)
	_, err = v.GetMetricWith(Labels{})
	require.Error(t, err)
	v.WithLabelValues().Observe(99)
	v.With(nil).Observe(99)

	out := render(t, v)
	assert.Contains(t, out, "s_count{path=\"/a\"} 2\n")
	assert.Contains(t, out, "s_sum{path=\"/b\"} 6\n")
	assert.Contains(t, out, `s{path="/a",quantile="0.5"} `)
	assert.NotContains(t, out, "99")
	assert.Equal(t, 1, strings.Count(logs.String(), "metric lookup failed"))
}

func TestNewConstSummary(t *testing.T) {
	d := NewDesc("rpc_seconds", "RPC latency.", []string{"method"}, Labels{"svc": "api"})
	m, err := NewConstSummary(d, 4, 2.5, map[float64]float64{0.9: 1.2, 0.5: 0.4}, "get")
	require.NoError(t, err)

	want := strings.Join([]string{
		"# HELP rpc_seconds RPC latency.",
		"# TYPE rpc_seconds summary",
		`rpc_seconds{method="get",quantile="0.5",svc="api"} 0.4`,
		`rpc_seconds{method="get",quantile="0.9",svc="api"} 1.2`,
		`rpc_seconds_sum{method="get",svc="api"} 2.5`,
		`rpc_seconds_count{method="get",svc="api"} 4`,
		"",
	}, "\n")
	c := &testCollector{
		describe: func(ch chan<- *Desc) { ch <- d },
		collect:  func(ch chan<- Metric) { ch <- m },
	}
	assert.Equal(t, want, render(t, c))

	t.Run("timestamp on every line without touching the source", func(t *testing.T) {
		ts := &testCollector{
			describe: func(ch chan<- *Desc) { ch <- d },
			collect:  func(ch chan<- Metric) { ch <- NewMetricWithTimestamp(time.UnixMilli(42), m) },
		}
		out := render(t, ts)
		assert.Equal(t, 4, strings.Count(out, " 42\n"))
		assert.Equal(t, want, render(t, c))
	})
	t.Run("errors", func(t *testing.T) {
		for name, tc := range map[string]struct {
			desc      *Desc
			quantiles map[float64]float64
			lvs       []string
			errMsg    string
		}{
			"invalid desc":   {NewDesc("bad-name", "", nil, nil), nil, nil, "invalid metric name"},
			"quantile label": {NewDesc("s", "", []string{"quantile"}, nil), nil, []string{"x"}, "reserved for summaries"},
			"bad quantile":   {d, map[float64]float64{-0.1: 1}, []string{"get"}, "outside [0, 1]"},
			"label count":    {d, nil, nil, "got 0 label values, want 1"},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := NewConstSummary(tc.desc, 1, 1, tc.quantiles, tc.lvs...)
				require.ErrorContains(t, err, tc.errMsg)
			})
		}
	})
}

func TestSummaryForwardedByCollector(t *testing.T) {
	s := NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{0.5: 0.05}})
	s.Observe(2)
	c := &testCollector{
		describe: s.Describe,
		collect:  s.Collect,
	}
	assert.Equal(t, render(t, s), render(t, c))
}

func TestSummaryConcurrent(t *testing.T) {
	s := NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{0.5: 0.05}})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 500 {
				s.Observe(float64(i))
			}
		})
	}
	wg.Go(func() {
		for range 20 {
			render(t, s)
		}
	})
	wg.Wait()
	assert.Contains(t, render(t, s), "s_count 4000\n")
}

func BenchmarkSummaryObserve(b *testing.B) {
	s := NewSummary(SummaryOpts{Name: "s", Objectives: map[float64]float64{0.5: 0.05, 0.9: 0.01, 0.99: 0.001}})
	b.ReportAllocs()
	for i := range b.N {
		s.Observe(float64(i % 1000))
	}
}
