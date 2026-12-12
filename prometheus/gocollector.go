package prometheus

import (
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"time"
)

// GoCollector exposes the Go runtime metrics (go_*) that upstream
// client_golang's NewGoCollector exposes by default, sampled at scrape time.
type GoCollector struct{}

// NewGoCollector returns a GoCollector ready to register.
func NewGoCollector() *GoCollector {
	return &GoCollector{}
}

var (
	goGoroutinesDesc = desc{
		fqName: "go_goroutines",
		help:   "Number of goroutines that currently exist.",
		typ:    typeGauge,
	}
	goThreadsDesc = desc{
		fqName: "go_threads",
		help:   "Number of OS threads created.",
		typ:    typeGauge,
	}
	goGCDurationDesc = desc{
		fqName: "go_gc_duration_seconds",
		help:   "A summary of the wall-time pause (stop-the-world) duration in garbage collection cycles.",
		typ:    typeSummary,
	}
	goLastGCDesc = desc{
		fqName: "go_memstats_last_gc_time_seconds",
		help:   "Number of seconds since 1970 of last garbage collection.",
		typ:    typeGauge,
	}
	goInfoDesc = desc{
		fqName:    "go_info",
		help:      "Information about the Go environment.",
		typ:       typeGauge,
		varLabels: []string{"version"},
	}
)

// rmMetric is the sum of runtime/metrics values, read without the
// stop-the-world pause of runtime.ReadMemStats.
type rmMetric struct {
	desc
	sources []string
}

func rmGauge(name, help string, sources ...string) rmMetric {
	return rmMetric{
		desc: desc{
			fqName: name,
			help:   help,
			typ:    typeGauge,
		},
		sources: sources,
	}
}

func rmCounter(name, help string, sources ...string) rmMetric {
	m := rmGauge(name, help, sources...)
	m.typ = typeCounter
	return m
}

const (
	rmHeapObjects  string = "/memory/classes/heap/objects:bytes"
	rmHeapUnused   string = "/memory/classes/heap/unused:bytes"
	rmHeapReleased string = "/memory/classes/heap/released:bytes"
	rmHeapFree     string = "/memory/classes/heap/free:bytes"
	rmHeapStacks   string = "/memory/classes/heap/stacks:bytes"
	rmMSpanInuse   string = "/memory/classes/metadata/mspan/inuse:bytes"
	rmMCacheInuse  string = "/memory/classes/metadata/mcache/inuse:bytes"
	rmTinyAllocs   string = "/gc/heap/tiny/allocs:objects"
)

// The mapping from runtime/metrics to go_memstats_* follows upstream.
var rmMetrics = []rmMetric{
	rmGauge("go_memstats_alloc_bytes", "Number of bytes allocated in heap and currently in use. Equals to /memory/classes/heap/objects:bytes.",
		rmHeapObjects),
	rmCounter("go_memstats_alloc_bytes_total", "Total number of bytes allocated in heap until now, even if released already. Equals to /gc/heap/allocs:bytes.",
		"/gc/heap/allocs:bytes"),
	rmGauge("go_memstats_sys_bytes", "Number of bytes obtained from system. Equals to /memory/classes/total:byte.",
		"/memory/classes/total:bytes"),
	rmCounter("go_memstats_mallocs_total", "Total number of heap objects allocated, both live and gc-ed. Semantically a counter version for go_memstats_heap_objects gauge. Equals to /gc/heap/allocs:objects + /gc/heap/tiny/allocs:objects.",
		"/gc/heap/allocs:objects", rmTinyAllocs),
	rmCounter("go_memstats_frees_total", "Total number of heap objects frees. Equals to /gc/heap/frees:objects + /gc/heap/tiny/allocs:objects.",
		"/gc/heap/frees:objects", rmTinyAllocs),
	rmGauge("go_memstats_heap_alloc_bytes", "Number of heap bytes allocated and currently in use, same as go_memstats_alloc_bytes. Equals to /memory/classes/heap/objects:bytes.",
		rmHeapObjects),
	rmGauge("go_memstats_heap_sys_bytes", "Number of heap bytes obtained from system. Equals to /memory/classes/heap/objects:bytes + /memory/classes/heap/unused:bytes + /memory/classes/heap/released:bytes + /memory/classes/heap/free:bytes.",
		rmHeapObjects, rmHeapUnused, rmHeapReleased, rmHeapFree),
	rmGauge("go_memstats_heap_idle_bytes", "Number of heap bytes waiting to be used. Equals to /memory/classes/heap/released:bytes + /memory/classes/heap/free:bytes.",
		rmHeapReleased, rmHeapFree),
	rmGauge("go_memstats_heap_inuse_bytes", "Number of heap bytes that are in use. Equals to /memory/classes/heap/objects:bytes + /memory/classes/heap/unused:bytes",
		rmHeapObjects, rmHeapUnused),
	rmGauge("go_memstats_heap_released_bytes", "Number of heap bytes released to OS. Equals to /memory/classes/heap/released:bytes.",
		rmHeapReleased),
	rmGauge("go_memstats_heap_objects", "Number of currently allocated objects. Equals to /gc/heap/objects:objects.",
		"/gc/heap/objects:objects"),
	rmGauge("go_memstats_stack_inuse_bytes", "Number of bytes obtained from system for stack allocator in non-CGO environments. Equals to /memory/classes/heap/stacks:bytes.",
		rmHeapStacks),
	rmGauge("go_memstats_stack_sys_bytes", "Number of bytes obtained from system for stack allocator. Equals to /memory/classes/heap/stacks:bytes + /memory/classes/os-stacks:bytes.",
		rmHeapStacks, "/memory/classes/os-stacks:bytes"),
	rmGauge("go_memstats_mspan_inuse_bytes", "Number of bytes in use by mspan structures. Equals to /memory/classes/metadata/mspan/inuse:bytes.",
		rmMSpanInuse),
	rmGauge("go_memstats_mspan_sys_bytes", "Number of bytes used for mspan structures obtained from system. Equals to /memory/classes/metadata/mspan/inuse:bytes + /memory/classes/metadata/mspan/free:bytes.",
		rmMSpanInuse, "/memory/classes/metadata/mspan/free:bytes"),
	rmGauge("go_memstats_mcache_inuse_bytes", "Number of bytes in use by mcache structures. Equals to /memory/classes/metadata/mcache/inuse:bytes.",
		rmMCacheInuse),
	rmGauge("go_memstats_mcache_sys_bytes", "Number of bytes used for mcache structures obtained from system. Equals to /memory/classes/metadata/mcache/inuse:bytes + /memory/classes/metadata/mcache/free:bytes.",
		rmMCacheInuse, "/memory/classes/metadata/mcache/free:bytes"),
	rmGauge("go_memstats_buck_hash_sys_bytes", "Number of bytes used by the profiling bucket hash table. Equals to /memory/classes/profiling/buckets:bytes.",
		"/memory/classes/profiling/buckets:bytes"),
	rmGauge("go_memstats_gc_sys_bytes", "Number of bytes used for garbage collection system metadata. Equals to /memory/classes/metadata/other:bytes.",
		"/memory/classes/metadata/other:bytes"),
	rmGauge("go_memstats_other_sys_bytes", "Number of bytes used for other system allocations. Equals to /memory/classes/other:bytes.",
		"/memory/classes/other:bytes"),
	rmGauge("go_memstats_next_gc_bytes", "Number of heap bytes when next garbage collection will take place. Equals to /gc/heap/goal:bytes.",
		"/gc/heap/goal:bytes"),
	rmGauge("go_gc_gogc_percent", "Heap size target percentage configured by the user, otherwise 100. This value is set by the GOGC environment variable, and the runtime/debug.SetGCPercent function.",
		"/gc/gogc:percent"),
	rmGauge("go_gc_gomemlimit_bytes", "Go runtime memory limit configured by the user, otherwise math.MaxInt64. This value is set by the GOMEMLIMIT environment variable, and the runtime/debug.SetMemoryLimit function.",
		"/gc/gomemlimit:bytes"),
	rmGauge("go_sched_gomaxprocs_threads", "The current runtime.GOMAXPROCS setting, or the number of operating system threads that can execute user-level Go code simultaneously.",
		"/sched/gomaxprocs:threads"),
}

var rmSourceNames = func() []string {
	var names []string
	for _, m := range rmMetrics {
		names = append(names, m.sources...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}()

func (c *GoCollector) describe() []desc {
	descs := make([]desc, 0, 5+len(rmMetrics))
	descs = append(descs, goGoroutinesDesc, goThreadsDesc, goGCDurationDesc, goLastGCDesc, goInfoDesc)
	for _, m := range rmMetrics {
		descs = append(descs, m.desc)
	}
	return descs
}

func (c *GoCollector) collect() []metricFamily {
	threads, _ := runtime.ThreadCreateProfile(nil)

	var stats debug.GCStats
	stats.PauseQuantiles = make([]time.Duration, 5)
	debug.ReadGCStats(&stats)

	fams := make([]metricFamily, 0, 5+len(rmMetrics))
	fams = append(fams,
		singleSample(goGoroutinesDesc, float64(runtime.NumGoroutine())),
		singleSample(goThreadsDesc, float64(threads)),
		gcDurationFamily(&stats),
		singleSample(goLastGCDesc, float64(stats.LastGC.UnixNano())/1e9),
		metricFamily{
			desc: goInfoDesc,
			samples: []sample{{
				name:   goInfoDesc.fqName,
				labels: []labelPair{{name: "version", value: runtime.Version()}},
				value:  1,
			}},
		},
	)

	values := readRuntimeMetrics()
	for _, m := range rmMetrics {
		var v float64
		for _, src := range m.sources {
			v += values[src]
		}
		fams = append(fams, singleSample(m.desc, v))
	}
	return fams
}

func singleSample(d desc, v float64) metricFamily {
	return metricFamily{
		desc:    d,
		samples: []sample{{name: d.fqName, value: v}},
	}
}

// gcDurationFamily renders the five pause quantiles ReadGCStats returns as
// quantiles 0, 0.25, 0.5, 0.75, and 1.
func gcDurationFamily(stats *debug.GCStats) metricFamily {
	samples := make([]sample, 0, len(stats.PauseQuantiles)+2)
	for i, q := range stats.PauseQuantiles {
		samples = append(samples, sample{
			name:   goGCDurationDesc.fqName,
			labels: []labelPair{{name: "quantile", value: formatFloat(float64(i) / float64(len(stats.PauseQuantiles)-1))}},
			value:  q.Seconds(),
		})
	}
	samples = append(samples,
		sample{
			name:  "go_gc_duration_seconds_sum",
			value: stats.PauseTotal.Seconds(),
		},
		sample{
			name:  "go_gc_duration_seconds_count",
			value: float64(stats.NumGC),
		},
	)
	return metricFamily{
		desc:    goGCDurationDesc,
		samples: samples,
	}
}

// readRuntimeMetrics reads every source once. All sources are uint64; a name
// the runtime does not support reads as zero, as upstream does.
func readRuntimeMetrics() map[string]float64 {
	samples := make([]metrics.Sample, len(rmSourceNames))
	for i, name := range rmSourceNames {
		samples[i].Name = name
	}
	metrics.Read(samples)

	values := make(map[string]float64, len(samples))
	for _, s := range samples {
		if s.Value.Kind() == metrics.KindUint64 {
			values[s.Name] = float64(s.Value.Uint64())
		}
	}
	return values
}
