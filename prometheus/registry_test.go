package prometheus

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestRegistryRegister(t *testing.T) {
	t.Run("duplicate name errors", func(t *testing.T) {
		r := NewRegistry()
		require.NoError(t, r.Register(NewCounter(CounterOpts{Name: "dup"})))
		require.ErrorContains(t, r.Register(NewGauge(GaugeOpts{Name: "dup"})), "duplicate")
	})
	t.Run("non-metric errors", func(t *testing.T) {
		require.ErrorContains(t, NewRegistry().Register("not a metric"), "not a registrable metric")
	})
	t.Run("invalid metric is not registered", func(t *testing.T) {
		r := NewRegistry()
		require.Error(t, r.Register(NewCounterVec(CounterOpts{Name: "c"}, []string{"bad-label"})))
		require.NoError(t, r.Register(NewCounter(CounterOpts{Name: "c"})))
	})
	t.Run("histogram series names collide", func(t *testing.T) {
		r := NewRegistry()
		require.NoError(t, r.Register(NewHistogram(HistogramOpts{Name: "h"})))
		require.ErrorContains(t, r.Register(NewCounter(CounterOpts{Name: "h_count"})), `duplicate metric "h_count"`)

		r = NewRegistry()
		require.NoError(t, r.Register(NewGauge(GaugeOpts{Name: "x_bucket"})))
		require.ErrorContains(t, r.Register(NewHistogram(HistogramOpts{Name: "x"})), `duplicate metric "x_bucket"`)
	})
	t.Run("invalid UTF-8 const label value", func(t *testing.T) {
		c := NewCounter(CounterOpts{Name: "c", ConstLabels: Labels{"a": "\xff"}})
		require.ErrorContains(t, NewRegistry().Register(c), "not valid UTF-8")
	})
	t.Run("unregister frees histogram series names", func(t *testing.T) {
		r := NewRegistry()
		h := NewHistogram(HistogramOpts{Name: "h"})
		require.NoError(t, r.Register(h))
		require.True(t, r.Unregister(h))
		require.NoError(t, r.Register(NewCounter(CounterOpts{Name: "h_sum"})))
	})
	t.Run("unregister", func(t *testing.T) {
		r := NewRegistry()
		c := NewCounter(CounterOpts{Name: "c"})
		require.NoError(t, r.Register(c))
		assert.False(t, r.Unregister(NewCounter(CounterOpts{Name: "c"})))
		assert.False(t, r.Unregister("not a metric"))
		assert.True(t, r.Unregister(c))
		assert.False(t, r.Unregister(c))
		require.NoError(t, r.Register(c))
	})
	t.Run("all vec types register", func(t *testing.T) {
		r := NewRegistry()
		require.NoError(t, r.Register(NewCounterVec(CounterOpts{Name: "cv"}, []string{"k"})))
		require.NoError(t, r.Register(NewGaugeVec(GaugeOpts{Name: "gv"}, []string{"k"})))
		require.NoError(t, r.Register(NewHistogramVec(HistogramOpts{Name: "hv"}, []string{"k"})))
	})
}

func TestRegistryWrite(t *testing.T) {
	t.Run("families sorted by name", func(t *testing.T) {
		b := NewCounter(CounterOpts{Name: "b"})
		a := NewCounter(CounterOpts{Name: "a"})
		assert.Equal(t, "# TYPE a counter\na 0\n# TYPE b counter\nb 0\n", render(t, b, a))
	})
	t.Run("escaping", func(t *testing.T) {
		c := NewCounter(CounterOpts{
			Name:        "c",
			Help:        "line one\nline two \\ end",
			ConstLabels: map[string]string{"path": "a\"b\\c\nd"},
		})
		c.Inc()
		out := render(t, c)
		assert.Contains(t, out, `# HELP c line one\nline two \\ end`)
		assert.Contains(t, out, `c{path="a\"b\\c\nd"} 1`)
	})
	t.Run("no help omits help line", func(t *testing.T) {
		assert.Equal(t, "# TYPE nohelp counter\nnohelp 0\n", render(t, NewCounter(CounterOpts{Name: "nohelp"})))
	})
	t.Run("write error is returned", func(t *testing.T) {
		r := NewRegistry()
		require.NoError(t, r.Register(NewCounter(CounterOpts{Name: "c"})))
		require.ErrorContains(t, r.Write(failWriter{}), "write failed")
	})
}

func TestFormatFloat(t *testing.T) {
	assert.Equal(t, "1", formatFloat(1))
	assert.Equal(t, "0.5", formatFloat(0.5))
	assert.Equal(t, "+Inf", formatFloat(math.Inf(1)))
	assert.Equal(t, "-Inf", formatFloat(math.Inf(-1)))
	assert.Equal(t, "NaN", formatFloat(math.NaN()))
}

func BenchmarkRegistryWrite(b *testing.B) {
	r := NewRegistry()
	v := NewHistogramVec(HistogramOpts{Name: "lat"}, []string{"path"})
	for _, path := range []string{"/a", "/b", "/c"} {
		h, err := v.GetMetricWithLabelValues(path)
		if err != nil {
			b.Fatal(err)
		}
		h.Observe(0.1)
	}
	if err := r.Register(v); err != nil {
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

func FuzzLabelValueEscaping(f *testing.F) {
	for _, seed := range []string{"", "plain", "a\"b", `a\b`, "a\nb", "\\n"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if !utf8.ValidString(value) {
			t.Skip()
		}
		c := NewCounter(CounterOpts{Name: "c", ConstLabels: map[string]string{"v": value}})
		var b strings.Builder
		r := NewRegistry()
		require.NoError(t, r.Register(c))
		require.NoError(t, r.Write(&b))

		lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
		require.Len(t, lines, 2)
		quoted := strings.TrimSuffix(strings.TrimPrefix(lines[1], "c{v="), "} 0")
		got, err := strconv.Unquote(quoted)
		require.NoError(t, err)
		assert.Equal(t, value, got)
	})
}
