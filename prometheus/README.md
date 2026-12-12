# prometheus

A zero-dependency, text-exposition-only subset of
[github.com/prometheus/client_golang](https://github.com/prometheus/client_golang).
Constructors, option structs, and metric names match upstream, so most call
sites port over unchanged. The API never panics: where upstream panics, this
package returns an error (`GetMetricWith*`, `Register`, bucket helpers,
`InstrumentMetricHandler`), discards and logs (`WithLabelValues`, `With`), or
ignores the call (a negative `Counter.Add`).

Only the Prometheus [text exposition format](https://prometheus.io/docs/instrumenting/exposition_formats/#text-based-format)
is produced. Not included: protobuf and OpenMetrics output, native histograms,
exemplars, `NewConstHistogram`, the panicking
`MustNew*` constructors, curried vecs, `Wrap*`, the global default registry,
and the process collector.

## Supported API

| This package | Upstream equivalent |
| --- | --- |
| `NewCounter(CounterOpts)` / `Counter` (`Inc`, `Add`) | `prometheus.NewCounter` |
| `NewGauge(GaugeOpts)` / `Gauge` (`Set`, `Inc`, `Dec`, `Add`, `Sub`, `SetToCurrentTime`) | `prometheus.NewGauge` |
| `NewHistogram(HistogramOpts)` / `Histogram` (`Observe`) | `prometheus.NewHistogram` |
| `NewSummary(SummaryOpts)` / `Summary` (`Observe`) | `prometheus.NewSummary` |
| `NewCounterFunc`, `NewGaugeFunc` | same names upstream |
| `NewCounterVec`, `NewGaugeVec`, `NewHistogramVec`, `NewSummaryVec` | same names upstream |
| Vec `GetMetricWithLabelValues`, `GetMetricWith` | same names upstream |
| Vec `WithLabelValues`, `With` | same names upstream (no panic, see below) |
| Vec `Delete`, `DeleteLabelValues`, `DeletePartialMatch`, `Reset` | same names upstream |
| `Opts`, `CounterOpts`, `GaugeOpts`, `HistogramOpts`, `SummaryOpts`, `Labels` | same names upstream |
| `DefBuckets`, `LinearBuckets`, `ExponentialBuckets`, `ExponentialBucketsRange` | same names upstream (helpers return an error) |
| `Observer`, `ObserverFunc`, `NewTimer` / `ObserveDuration` | same names upstream |
| `BuildFQName` | same name upstream |
| `Collector` (`Describe`, `Collect`), `Metric`, `DescribeByCollect` | same names upstream |
| `NewDesc` / `Desc.Err` | same names upstream |
| `NewConstMetric` with `CounterValue`, `GaugeValue`, `UntypedValue` | same names upstream |
| `NewConstSummary` | same name upstream |
| `NewMetricWithTimestamp` | same name upstream |
| `DefMaxAge`, `DefAgeBuckets`, `DefBufCap` | same names upstream |
| `Describe` / `Collect` on Counter, Gauge, Histogram, Summary, and vecs | same names upstream |
| `NewRegistry()` / `Register` / `Unregister` / `Write` | `prometheus.NewRegistry` |
| `NewGoCollector()` | `collectors.NewGoCollector()` default metric set |
| `HandlerFor(reg, HandlerOpts)` | `promhttp.HandlerFor` |
| `InstrumentMetricHandler(reg, handler)` | `promhttp.InstrumentMetricHandler` |

Upstream panics when `WithLabelValues` or `With` fail. Here they return a
stand-in metric that is never exported, so updates to it are discarded, and log
the vec's first lookup error with `slog`; later errors on the same vec are not
logged, so a bad call on a hot path cannot flood the log. Use
`GetMetricWithLabelValues` and `GetMetricWith` to handle the error yourself.
`Opts.Unit` is accepted and ignored, since the text format has no unit.

## Usage

```go
reg := prometheus.NewRegistry()

requests := prometheus.NewCounterVec(
	prometheus.CounterOpts{Name: "http_requests_total", Help: "total requests"},
	[]string{"method", "code"},
)
if err := reg.Register(requests); err != nil {
	return err
}
if err := reg.Register(prometheus.NewGoCollector()); err != nil {
	return err
}

requests.WithLabelValues("GET", "200").Inc()

// Or handle the lookup error yourself:
c, err := requests.GetMetricWith(prometheus.Labels{"method": "GET", "code": "200"})
if err != nil {
	return err
}
c.Inc()

handler, err := prometheus.InstrumentMetricHandler(reg, prometheus.HandlerFor(reg, prometheus.HandlerOpts{}))
if err != nil {
	return err
}
mux := http.NewServeMux()
mux.Handle("/metrics", handler)
```

## Custom collectors and timestamps

A `Collector` builds metrics at scrape time, for example to mirror values read
from another system. `NewMetricWithTimestamp` attaches the time the value was
measured; it is written as milliseconds after the value.

```go
type sensorCollector struct {
	temp *prometheus.Desc
}

func (c *sensorCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.temp }

func (c *sensorCollector) Collect(ch chan<- prometheus.Metric) {
	for _, r := range readSensors() {
		m, err := prometheus.NewConstMetric(c.temp, prometheus.GaugeValue, r.Celsius, r.Room)
		if err != nil {
			slog.Error("sensor metric", "error", err)
			continue
		}
		ch <- prometheus.NewMetricWithTimestamp(r.ReadAt, m)
	}
}

c := &sensorCollector{temp: prometheus.NewDesc("room_temperature_celsius", "Temperature.", []string{"room"}, nil)}
if err := reg.Register(c); err != nil {
	return err
}
```

Output: `room_temperature_celsius{room="office"} 22.5 1700000000123`.

Prometheus does not mark a series with an explicit timestamp stale when it
disappears (it lingers in queries for up to 5 minutes), and by default it
rejects samples older than about an hour.

Differences from upstream:

- `Metric` has no `Desc()` or `Write()` method; it is produced only by this
  package (`NewConstMetric`, `NewConstSummary`, `NewMetricWithTimestamp`, or a
  Counter, Gauge, Histogram, or Summary), not implemented by callers.
- A panic in `Describe` or `Collect` is logged and the rest of the scrape is
  served.
- At scrape time, a metric whose type conflicts with its family, a repeated
  series, or a family name another registration already emits is dropped and
  logged, instead of failing the scrape.
- A Collector whose `Describe` sends nothing is registered unchecked.

## Behavior notes

- `Register` rejects:
  - an invalid metric name (`[a-zA-Z_:][a-zA-Z0-9_:]*`) or label name
    (`[a-zA-Z_][a-zA-Z0-9_]*`, no `__` prefix);
  - a label name used twice across const and variable labels, and `le` on a
    histogram, and `quantile` on a summary;
  - a summary with a negative `MaxAge` or an objective outside [0, 1];
  - a const label value that is not valid UTF-8;
  - a series name already taken, including a histogram's `_bucket`, `_sum`,
    and `_count` series and a summary's `_sum` and `_count`.
- `GetMetricWith*` return an error on a label count or name mismatch, or a
  label value that is not valid UTF-8.
- `Unregister` matches the exact value passed to `Register`, so a Collector of
  a non-comparable type cannot be unregistered.
- Histogram buckets are sorted and deduplicated; a `+Inf` bound is dropped
  because the `+Inf` bucket is always emitted. NaN observations count in the
  `+Inf` bucket.
- Summary quantiles are estimated with a t-digest (`gokit/tdigest`) over a
  sliding `MaxAge` window rotated in `AgeBuckets` steps; the `Objectives`
  error values and `BufCap` are accepted but unused. With no observation in
  the window a quantile is `NaN`; `_sum` and `_count` cover the whole
  lifetime. NaN observations count in `_sum` and `_count` only. A Summary
  takes a mutex per observation.
- Counter, Gauge, and Histogram updates are lock-free. Whole-number counter
  increments use a plain atomic add.
- Output is deterministic: families sorted by name, series sorted by label
  values in label-name order, histogram buckets ascending.
- `NewGoCollector` reads memory statistics from `runtime/metrics`, so a scrape
  does not stop the world. It exposes `go_goroutines`, `go_threads`,
  `go_info`, `go_gc_duration_seconds`, the `go_memstats_*` set,
  `go_gc_gogc_percent`, `go_gc_gomemlimit_bytes`, and
  `go_sched_gomaxprocs_threads`.
- `HandlerFor` serves `GET` and `HEAD` with content type
  `text/plain; version=0.0.4`; other methods get `405`. It gzips the response
  when the scraper accepts gzip (unless `DisableCompression`), limits the
  output to repeated `name[]` query parameters, and answers `503` past
  `MaxRequestsInFlight` or `Timeout`.
