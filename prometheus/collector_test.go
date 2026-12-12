package prometheus

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testCollector is a custom Collector driven by plain functions.
type testCollector struct {
	describe func(chan<- *Desc)
	collect  func(chan<- Metric)
}

func (c *testCollector) Describe(ch chan<- *Desc) { c.describe(ch) }
func (c *testCollector) Collect(ch chan<- Metric) { c.collect(ch) }

func mustConst(t *testing.T, d *Desc, vt ValueType, v float64, lvs ...string) Metric {
	t.Helper()
	m, err := NewConstMetric(d, vt, v, lvs...)
	require.NoError(t, err)
	return m
}

func TestCustomCollector(t *testing.T) {
	temp := NewDesc("room_temperature_celsius", "Temperature.", []string{"room"}, Labels{"site": "a"})
	reads := NewDesc("sensor_reads_total", "", nil, nil)
	raw := NewDesc("sensor_raw", "", nil, nil)
	c := &testCollector{
		describe: func(ch chan<- *Desc) {
			ch <- temp
			ch <- temp
			ch <- reads
			ch <- raw
			ch <- nil
		},
		collect: func(ch chan<- Metric) {
			ch <- mustConst(t, temp, GaugeValue, 22.5, "office")
			ch <- mustConst(t, temp, GaugeValue, 19, "hall")
			ch <- mustConst(t, reads, CounterValue, 7)
			ch <- mustConst(t, raw, UntypedValue, -1)
		},
	}
	want := strings.Join([]string{
		"# HELP room_temperature_celsius Temperature.",
		"# TYPE room_temperature_celsius gauge",
		`room_temperature_celsius{room="hall",site="a"} 19`,
		`room_temperature_celsius{room="office",site="a"} 22.5`,
		"# TYPE sensor_raw untyped",
		"sensor_raw -1",
		"# TYPE sensor_reads_total counter",
		"sensor_reads_total 7",
		"",
	}, "\n")
	assert.Equal(t, want, render(t, c))
}

func TestMetricWithTimestamp(t *testing.T) {
	ts := time.UnixMilli(1700000000123)
	d := NewDesc("last_seen", "", []string{"host"}, nil)
	counter := NewCounter(CounterOpts{Name: "events_total"})
	counter.Add(3)
	h := NewHistogram(HistogramOpts{Name: "h", Buckets: []float64{1}})
	h.Observe(0.5)

	c := &testCollector{
		describe: func(ch chan<- *Desc) {
			ch <- d
			counter.Describe(ch)
			h.Describe(ch)
		},
		collect: func(ch chan<- Metric) {
			ch <- NewMetricWithTimestamp(ts, mustConst(t, d, GaugeValue, 1, "a"))
			ch <- NewMetricWithTimestamp(time.Time{}, mustConst(t, d, GaugeValue, 2, "b"))
			ch <- NewMetricWithTimestamp(ts, counter)
			ch <- NewMetricWithTimestamp(ts, h)
		},
	}
	out := render(t, c)
	assert.Contains(t, out, "last_seen{host=\"a\"} 1 1700000000123\n")
	assert.Contains(t, out, "last_seen{host=\"b\"} 2\n")
	assert.Contains(t, out, "events_total 3 1700000000123\n")
	assert.Contains(t, out, "h_bucket{le=\"1\"} 1 1700000000123\n")
	assert.Contains(t, out, "h_count 1 1700000000123\n")

	t.Run("source metric keeps no timestamp", func(t *testing.T) {
		assert.Contains(t, render(t, counter), "events_total 3\n")
	})
}

func TestNewConstMetricErrors(t *testing.T) {
	d := NewDesc("m", "", []string{"a"}, nil)
	for name, tc := range map[string]struct {
		desc   *Desc
		vt     ValueType
		lvs    []string
		errMsg string
	}{
		"invalid desc":        {NewDesc("bad-name", "", nil, nil), GaugeValue, nil, "invalid metric name"},
		"unknown value type":  {d, ValueType(9), []string{"x"}, "unknown value type 9"},
		"label count":         {d, GaugeValue, nil, "got 0 label values, want 1"},
		"invalid UTF-8 value": {d, GaugeValue, []string{"\xff"}, "not valid UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewConstMetric(tc.desc, tc.vt, 1, tc.lvs...)
			require.ErrorContains(t, err, tc.errMsg)
		})
	}
	assert.NoError(t, d.Err())
	assert.Error(t, NewDesc("m", "", []string{"a", "a"}, nil).Err())
}

func TestCollectorForwardsBuiltins(t *testing.T) {
	vec := NewCounterVec(CounterOpts{Name: "requests_total"}, []string{"code"})
	vec.WithLabelValues("500").Inc()
	vec.WithLabelValues("200").Add(2)
	g := NewGauge(GaugeOpts{Name: "up"})
	g.Set(1)
	counter := NewCounter(CounterOpts{Name: "events_total"})
	counter.Inc()
	h := NewHistogram(HistogramOpts{Name: "latency", Buckets: []float64{1}})
	h.Observe(0.5)
	c := &testCollector{
		describe: func(ch chan<- *Desc) {
			vec.Describe(ch)
			g.Describe(ch)
			counter.Describe(ch)
			h.Describe(ch)
		},
		collect: func(ch chan<- Metric) {
			vec.Collect(ch)
			g.Collect(ch)
			counter.Collect(ch)
			h.Collect(ch)
		},
	}
	assert.Equal(t, render(t, vec, g, counter, h), render(t, c))

	r := NewRegistry()
	require.NoError(t, r.Register(c))
	require.ErrorContains(t, r.Register(NewGauge(GaugeOpts{Name: "up"})), "duplicate")
}

func TestDescribeByCollect(t *testing.T) {
	d := NewDesc("dbc", "", nil, nil)
	c := &testCollector{collect: func(ch chan<- Metric) { ch <- mustConst(t, d, GaugeValue, 1) }}
	c.describe = func(ch chan<- *Desc) { DescribeByCollect(c, ch) }

	r := NewRegistry()
	require.NoError(t, r.Register(c))
	require.ErrorContains(t, r.Register(NewGauge(GaugeOpts{Name: "dbc"})), "duplicate")
}

func TestCustomCollectorChecks(t *testing.T) {
	t.Run("invalid desc rejected on register", func(t *testing.T) {
		c := &testCollector{describe: func(ch chan<- *Desc) { ch <- NewDesc("bad-name", "", nil, nil) }}
		require.ErrorContains(t, NewRegistry().Register(c), "invalid metric name")
	})
	t.Run("conflicting type and duplicate series dropped", func(t *testing.T) {
		logs := captureLog(t)
		d := NewDesc("m", "", []string{"a"}, nil)
		c := &testCollector{
			describe: func(ch chan<- *Desc) { ch <- d },
			collect: func(ch chan<- Metric) {
				ch <- mustConst(t, d, GaugeValue, 1, "x")
				ch <- mustConst(t, d, CounterValue, 2, "y")
				ch <- mustConst(t, d, GaugeValue, 3, "x")
			},
		}
		assert.Equal(t, "# TYPE m gauge\nm{a=\"x\"} 1\n", render(t, c))
		assert.Contains(t, logs.String(), "conflicting type")
		assert.Contains(t, logs.String(), "duplicate")
	})
	t.Run("unchecked collector cannot duplicate a family", func(t *testing.T) {
		logs := captureLog(t)
		g := NewGauge(GaugeOpts{Name: "up"})
		c := &testCollector{
			describe: func(chan<- *Desc) {},
			collect:  func(ch chan<- Metric) { ch <- mustConst(t, NewDesc("up", "", nil, nil), GaugeValue, 5) },
		}
		assert.Equal(t, "# TYPE up gauge\nup 0\n", render(t, g, c))
		assert.Contains(t, logs.String(), "collected twice")
	})
	t.Run("panicking collector is logged, not fatal", func(t *testing.T) {
		logs := captureLog(t)
		c := &testCollector{
			describe: func(chan<- *Desc) { panic("describe boom") },
			collect:  func(chan<- Metric) { panic("collect boom") },
		}
		assert.Equal(t, "# TYPE up gauge\nup 0\n", render(t, NewGauge(GaugeOpts{Name: "up"}), c))
		assert.Contains(t, logs.String(), "describe boom")
		assert.Contains(t, logs.String(), "collect boom")
	})
}

// sliceCollector has a non-comparable type.
type sliceCollector []Metric

func (sliceCollector) Describe(chan<- *Desc) {}
func (s sliceCollector) Collect(ch chan<- Metric) {
	for _, m := range s {
		ch <- m
	}
}

func TestUnregisterCollector(t *testing.T) {
	r := NewRegistry()
	d := NewDesc("x", "", nil, nil)
	c := &testCollector{
		describe: func(ch chan<- *Desc) { ch <- d },
		collect:  func(ch chan<- Metric) { ch <- mustConst(t, d, GaugeValue, 1) },
	}
	require.NoError(t, r.Register(c))
	assert.True(t, r.Unregister(c))
	require.NoError(t, r.Register(NewGauge(GaugeOpts{Name: "x"})))

	s := sliceCollector{mustConst(t, NewDesc("y", "", nil, nil), GaugeValue, 1)}
	require.NoError(t, r.Register(s))
	assert.False(t, r.Unregister(s))
	assert.False(t, r.Unregister(nil))
}

func BenchmarkCustomCollector(b *testing.B) {
	d := NewDesc("m", "", []string{"a"}, nil)
	c := &testCollector{
		describe: func(ch chan<- *Desc) { ch <- d },
		collect: func(ch chan<- Metric) {
			for _, v := range []string{"x", "y", "z"} {
				m, err := NewConstMetric(d, GaugeValue, 1, v)
				if err != nil {
					b.Fatal(err)
				}
				ch <- NewMetricWithTimestamp(time.UnixMilli(1), m)
			}
		},
	}
	r := NewRegistry()
	if err := r.Register(c); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for range b.N {
		var sb strings.Builder
		if err := r.Write(&sb); err != nil {
			b.Fatal(err)
		}
	}
}
