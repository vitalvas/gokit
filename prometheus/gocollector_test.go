package prometheus

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func metricValue(t *testing.T, out, name string) float64 {
	t.Helper()
	for line := range strings.SplitSeq(out, "\n") {
		if value, ok := strings.CutPrefix(line, fmt.Sprintf("%s ", name)); ok {
			v, err := strconv.ParseFloat(value, 64)
			require.NoError(t, err)
			return v
		}
	}
	require.Failf(t, "metric not rendered", "%s", name)
	return 0
}

func TestGoCollector(t *testing.T) {
	runtime.GC()
	out := render(t, NewGoCollector())

	t.Run("upstream default names are rendered", func(t *testing.T) {
		for _, name := range []string{
			"go_goroutines",
			"go_threads",
			"go_memstats_last_gc_time_seconds",
			"go_memstats_alloc_bytes_total",
			"go_memstats_heap_objects",
			"go_gc_gogc_percent",
			"go_gc_gomemlimit_bytes",
			"go_sched_gomaxprocs_threads",
		} {
			assert.Contains(t, out, fmt.Sprintf("\n%s ", name), name)
		}
		for _, m := range rmMetrics {
			assert.Contains(t, out, fmt.Sprintf("# TYPE %s %s\n", m.fqName, m.typ))
			assert.GreaterOrEqual(t, metricValue(t, out, m.fqName), 0.0, m.fqName)
		}
	})
	t.Run("go_info has the runtime version", func(t *testing.T) {
		assert.Contains(t, out, fmt.Sprintf(`go_info{version="%s"} 1`, runtime.Version()))
	})
	t.Run("gc duration summary", func(t *testing.T) {
		assert.Contains(t, out, "# TYPE go_gc_duration_seconds summary\n")
		for _, q := range []string{"0", "0.25", "0.5", "0.75", "1"} {
			assert.Contains(t, out, fmt.Sprintf(`go_gc_duration_seconds{quantile="%s"} `, q))
		}
		assert.GreaterOrEqual(t, metricValue(t, out, "go_gc_duration_seconds_count"), 1.0)
		assert.Positive(t, metricValue(t, out, "go_gc_duration_seconds_sum"))
	})
	t.Run("live runtime values", func(t *testing.T) {
		assert.GreaterOrEqual(t, metricValue(t, out, "go_goroutines"), 1.0)
		assert.GreaterOrEqual(t, metricValue(t, out, "go_threads"), 1.0)
		assert.Positive(t, metricValue(t, out, "go_memstats_last_gc_time_seconds"))
		assert.Equal(t, float64(runtime.GOMAXPROCS(0)), metricValue(t, out, "go_sched_gomaxprocs_threads"))
		gogc := debug.SetGCPercent(-1)
		debug.SetGCPercent(gogc)
		assert.Equal(t, float64(gogc), metricValue(t, out, "go_gc_gogc_percent"))
	})
	t.Run("derived memstats are consistent", func(t *testing.T) {
		assert.Equal(t,
			metricValue(t, out, "go_memstats_heap_inuse_bytes")+metricValue(t, out, "go_memstats_heap_idle_bytes"),
			metricValue(t, out, "go_memstats_heap_sys_bytes"))
		assert.Equal(t, metricValue(t, out, "go_memstats_alloc_bytes"), metricValue(t, out, "go_memstats_heap_alloc_bytes"))
	})
	t.Run("describe matches collect", func(t *testing.T) {
		c := NewGoCollector()
		descs := c.describe()
		fams := c.collect()
		described := make([]string, 0, len(descs))
		for _, d := range descs {
			described = append(described, d.fqName)
		}
		collected := make([]string, 0, len(fams))
		for _, f := range fams {
			collected = append(collected, f.fqName)
		}
		assert.Equal(t, described, collected)
	})
	t.Run("duplicate registration rejected", func(t *testing.T) {
		r := NewRegistry()
		require.NoError(t, r.Register(NewGoCollector()))
		require.ErrorContains(t, r.Register(NewGoCollector()), "duplicate")
		require.ErrorContains(t, r.Register(NewCounter(CounterOpts{Name: "go_gc_duration_seconds_count"})), "duplicate")
	})
}

func BenchmarkGoCollector(b *testing.B) {
	c := NewGoCollector()
	b.ReportAllocs()
	for range b.N {
		c.collect()
	}
}
