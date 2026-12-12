package prometheus

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCounterVec(t *testing.T) {
	t.Run("children sorted by label values", func(t *testing.T) {
		v := NewCounterVec(CounterOpts{Name: "http_requests_total", Help: "requests"}, []string{"method", "code"})
		for _, lvs := range [][]string{{"POST", "500"}, {"GET", "200"}, {"GET", "200"}} {
			c, err := v.GetMetricWithLabelValues(lvs...)
			require.NoError(t, err)
			c.Inc()
		}
		want := strings.Join([]string{
			"# HELP http_requests_total requests",
			"# TYPE http_requests_total counter",
			`http_requests_total{code="200",method="GET"} 2`,
			`http_requests_total{code="500",method="POST"} 1`,
			"",
		}, "\n")
		assert.Equal(t, want, render(t, v))
	})
	t.Run("const labels merged", func(t *testing.T) {
		v := NewCounterVec(CounterOpts{Name: "c", ConstLabels: map[string]string{"z": "1"}}, []string{"a"})
		c, err := v.GetMetricWithLabelValues("x")
		require.NoError(t, err)
		c.Inc()
		assert.Contains(t, render(t, v), `c{a="x",z="1"} 1`)
	})
	t.Run("same values share a series", func(t *testing.T) {
		v := NewCounterVec(CounterOpts{Name: "c"}, []string{"k"})
		a, err := v.GetMetricWithLabelValues("x")
		require.NoError(t, err)
		b, err := v.GetMetricWithLabelValues("x")
		require.NoError(t, err)
		assert.Same(t, a, b)
	})
	t.Run("values cannot collide", func(t *testing.T) {
		v := NewCounterVec(CounterOpts{Name: "c"}, []string{"a", "b"})
		first, err := v.GetMetricWithLabelValues("a1:b", "c")
		require.NoError(t, err)
		second, err := v.GetMetricWithLabelValues("a", "b1:c")
		require.NoError(t, err)
		assert.NotSame(t, first, second)
	})
	t.Run("invalid UTF-8 value rejected", func(t *testing.T) {
		v := NewCounterVec(CounterOpts{Name: "c"}, []string{"a"})
		_, err := v.GetMetricWithLabelValues("\xff")
		require.ErrorContains(t, err, "not valid UTF-8")
	})
	t.Run("series sorted by values in label name order", func(t *testing.T) {
		v := NewCounterVec(CounterOpts{Name: "c"}, []string{"z", "a"})
		for _, lvs := range [][]string{{"1", "2"}, {"2", "1"}} {
			_, err := v.GetMetricWithLabelValues(lvs...)
			require.NoError(t, err)
		}
		assert.Equal(t, "# TYPE c counter\nc{a=\"1\",z=\"2\"} 0\nc{a=\"2\",z=\"1\"} 0\n", render(t, v))
	})
	t.Run("owns label names", func(t *testing.T) {
		names := []string{"original"}
		v := NewCounterVec(CounterOpts{Name: "c"}, names)
		names[0] = "changed"
		c, err := v.GetMetricWithLabelValues("value")
		require.NoError(t, err)
		c.Inc()
		assert.Contains(t, render(t, v), `c{original="value"} 1`)
	})
	t.Run("empty vec renders type only", func(t *testing.T) {
		assert.Equal(t, "# TYPE c counter\n", render(t, NewCounterVec(CounterOpts{Name: "c"}, []string{"k"})))
	})
}

func TestGaugeVec(t *testing.T) {
	v := NewGaugeVec(GaugeOpts{Name: "temp"}, []string{"room"})
	g, err := v.GetMetricWithLabelValues("kitchen")
	require.NoError(t, err)
	g.Set(21)
	assert.Contains(t, render(t, v), `temp{room="kitchen"} 21`)
}

func TestHistogramVec(t *testing.T) {
	v := NewHistogramVec(HistogramOpts{Name: "lat", Buckets: []float64{1}}, []string{"path"})
	h, err := v.GetMetricWithLabelValues("/a")
	require.NoError(t, err)
	h.Observe(0.5)
	out := render(t, v)
	assert.Contains(t, out, `lat_bucket{le="1",path="/a"} 1`)
	assert.Contains(t, out, `lat_bucket{le="+Inf",path="/a"} 1`)
	assert.Contains(t, out, `lat_count{path="/a"} 1`)
}

func TestVecGetMetricWith(t *testing.T) {
	cv := NewCounterVec(CounterOpts{Name: "c"}, []string{"method", "code"})
	c, err := cv.GetMetricWith(Labels{"code": "200", "method": "GET"})
	require.NoError(t, err)
	same, err := cv.GetMetricWithLabelValues("GET", "200")
	require.NoError(t, err)
	assert.Same(t, c, same)

	_, err = cv.GetMetricWith(Labels{"method": "GET"})
	require.ErrorContains(t, err, "got 1 labels, want 2")
	_, err = cv.GetMetricWith(Labels{"method": "GET", "other": "x"})
	require.ErrorContains(t, err, `missing label "code"`)

	g, err := NewGaugeVec(GaugeOpts{Name: "g"}, []string{"a"}).GetMetricWith(Labels{"a": "x"})
	require.NoError(t, err)
	g.Set(1)
	_, err = NewGaugeVec(GaugeOpts{Name: "g"}, []string{"a"}).GetMetricWith(Labels{})
	require.Error(t, err)

	h, err := NewHistogramVec(HistogramOpts{Name: "h"}, []string{"a"}).GetMetricWith(Labels{"a": "x"})
	require.NoError(t, err)
	h.Observe(1)
	_, err = NewHistogramVec(HistogramOpts{Name: "h"}, []string{"a"}).GetMetricWith(nil)
	require.Error(t, err)
}

func TestVecDelete(t *testing.T) {
	newVec := func(t *testing.T) *CounterVec {
		v := NewCounterVec(CounterOpts{Name: "c"}, []string{"a", "b"})
		for _, lvs := range [][]string{{"1", "x"}, {"1", "y"}, {"2", "x"}} {
			_, err := v.GetMetricWithLabelValues(lvs...)
			require.NoError(t, err)
		}
		return v
	}
	t.Run("delete label values", func(t *testing.T) {
		v := newVec(t)
		assert.True(t, v.DeleteLabelValues("1", "x"))
		assert.False(t, v.DeleteLabelValues("1", "x"))
		assert.False(t, v.DeleteLabelValues("1"))
		assert.NotContains(t, render(t, v), `c{a="1",b="x"}`)
	})
	t.Run("delete labels", func(t *testing.T) {
		v := newVec(t)
		assert.True(t, v.Delete(Labels{"a": "2", "b": "x"}))
		assert.False(t, v.Delete(Labels{"a": "2"}))
		assert.NotContains(t, render(t, v), `c{a="2",b="x"}`)
	})
	t.Run("delete partial match", func(t *testing.T) {
		v := newVec(t)
		assert.Equal(t, 0, v.DeletePartialMatch(Labels{"unknown": "1"}))
		assert.Equal(t, 2, v.DeletePartialMatch(Labels{"a": "1"}))
		assert.Equal(t, "# TYPE c counter\nc{a=\"2\",b=\"x\"} 0\n", render(t, v))
	})
	t.Run("reset", func(t *testing.T) {
		v := newVec(t)
		v.Reset()
		assert.Equal(t, "# TYPE c counter\n", render(t, v))
	})
}

func captureLog(t *testing.T) *strings.Builder {
	t.Helper()
	var buf strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestVecWithoutError(t *testing.T) {
	t.Run("valid lookups return the series", func(t *testing.T) {
		cv := NewCounterVec(CounterOpts{Name: "c"}, []string{"a"})
		cv.WithLabelValues("x").Inc()
		cv.With(Labels{"a": "x"}).Add(2)

		gv := NewGaugeVec(GaugeOpts{Name: "g"}, []string{"a"})
		gv.WithLabelValues("x").Set(5)
		gv.With(Labels{"a": "x"}).Dec()

		hv := NewHistogramVec(HistogramOpts{Name: "h", Buckets: []float64{1}}, []string{"a"})
		hv.WithLabelValues("x").Observe(0.5)
		hv.With(Labels{"a": "x"}).Observe(2)

		out := render(t, cv, gv, hv)
		assert.Contains(t, out, `c{a="x"} 3`)
		assert.Contains(t, out, `g{a="x"} 4`)
		assert.Contains(t, out, `h_count{a="x"} 2`)
	})
	t.Run("lookup errors discard updates and log once per vec", func(t *testing.T) {
		logs := captureLog(t)

		cv := NewCounterVec(CounterOpts{Name: "c"}, []string{"a"})
		cv.WithLabelValues().Inc()
		cv.With(Labels{"b": "x"}).Add(5)
		cv.WithLabelValues("\xff").Inc()

		gv := NewGaugeVec(GaugeOpts{Name: "g"}, []string{"a"})
		gv.WithLabelValues("x", "y").Set(1)
		gv.With(nil).SetToCurrentTime()

		hv := NewHistogramVec(HistogramOpts{Name: "h"}, []string{"a"})
		hv.WithLabelValues().Observe(1)
		hv.With(Labels{}).Observe(1)

		assert.Equal(t, "# TYPE c counter\n# TYPE g gauge\n# TYPE h histogram\n", render(t, cv, gv, hv))
		assert.Equal(t, 3, strings.Count(logs.String(), "metric lookup failed"))
		assert.Contains(t, logs.String(), "got 0 label values, want 1")
		assert.Contains(t, logs.String(), "got 2 label values, want 1")
	})
}

func TestVecLabelCountMismatch(t *testing.T) {
	_, err := NewCounterVec(CounterOpts{Name: "c"}, []string{"a", "b"}).GetMetricWithLabelValues("only-one")
	require.ErrorContains(t, err, "got 1 label values, want 2")
	_, err = NewGaugeVec(GaugeOpts{Name: "g"}, []string{"a"}).GetMetricWithLabelValues()
	require.Error(t, err)
	_, err = NewHistogramVec(HistogramOpts{Name: "h"}, nil).GetMetricWithLabelValues("x")
	require.Error(t, err)
}

func BenchmarkCounterVecGetMetric(b *testing.B) {
	v := NewCounterVec(CounterOpts{Name: "c"}, []string{"method", "code"})
	b.ReportAllocs()
	for range b.N {
		c, err := v.GetMetricWithLabelValues("GET", "200")
		if err != nil {
			b.Fatal(err)
		}
		c.Inc()
	}
}
