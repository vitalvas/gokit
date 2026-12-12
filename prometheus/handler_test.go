package prometheus

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failResponseWriter struct {
	header http.Header
	code   int
}

func (w *failResponseWriter) Header() http.Header       { return w.header }
func (w *failResponseWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }
func (w *failResponseWriter) WriteHeader(code int)      { w.code = code }

func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	r := NewRegistry()
	c := NewCounter(CounterOpts{Name: "hits_total", Help: "hits"})
	c.Add(3)
	require.NoError(t, r.Register(c))
	require.NoError(t, r.Register(NewGauge(GaugeOpts{Name: "other"})))
	return r
}

func serve(h http.Handler, method, target string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHandlerFor(t *testing.T) {
	const want = "# HELP hits_total hits\n# TYPE hits_total counter\nhits_total 3\n# TYPE other gauge\nother 0\n"
	h := HandlerFor(newTestRegistry(t), HandlerOpts{})

	t.Run("serves metrics on GET", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/metrics", nil)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, contentType, rec.Header().Get("Content-Type"))
		assert.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Equal(t, want, rec.Body.String())
	})
	t.Run("rejects non-GET", func(t *testing.T) {
		rec := serve(h, http.MethodPost, "/metrics", nil)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		assert.Equal(t, "GET, HEAD", rec.Header().Get("Allow"))
	})
	t.Run("gzip when accepted", func(t *testing.T) {
		for range 2 {
			rec := serve(h, http.MethodGet, "/metrics", http.Header{"Accept-Encoding": {"deflate, gzip;q=0.8"}})
			assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
			zr, err := gzip.NewReader(rec.Body)
			require.NoError(t, err)
			body, err := io.ReadAll(zr)
			require.NoError(t, err)
			assert.Equal(t, want, string(body))
		}
	})
	t.Run("gzip refused or disabled", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/metrics", http.Header{"Accept-Encoding": {"gzip;q=0"}})
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		disabled := HandlerFor(newTestRegistry(t), HandlerOpts{DisableCompression: true})
		rec = serve(disabled, http.MethodGet, "/metrics", http.Header{"Accept-Encoding": {"gzip"}})
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Empty(t, rec.Header().Get("Vary"))
		assert.Equal(t, want, rec.Body.String())
	})
	t.Run("name filter", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/metrics?name[]=other&name[]=missing", nil)
		assert.Equal(t, "# TYPE other gauge\nother 0\n", rec.Body.String())
	})
	t.Run("write error leaves status untouched", func(t *testing.T) {
		w := &failResponseWriter{header: make(http.Header)}
		h.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/metrics", nil))
		assert.Equal(t, contentType, w.header.Get("Content-Type"))
		assert.Zero(t, w.code)
	})
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"":                  false,
		"gzip":              true,
		"br, gzip":          true,
		" gzip ; q=0.5":     true,
		"gzip;q=0":          false,
		"gzip;q=bad":        false,
		"deflate, identity": false,
	} {
		assert.Equal(t, want, acceptsGzip(header), header)
	}
}

// blockingCollector holds every scrape until release is closed.
type blockingCollector struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingCollector) describe() []desc { return []desc{{fqName: "blocking", typ: typeGauge}} }

func (b *blockingCollector) collect() []metricFamily {
	b.entered <- struct{}{}
	<-b.release
	return []metricFamily{singleSample(desc{fqName: "blocking", typ: typeGauge}, 1)}
}

func TestHandlerForLimits(t *testing.T) {
	t.Run("max requests in flight", func(t *testing.T) {
		blocker := &blockingCollector{entered: make(chan struct{}), release: make(chan struct{})}
		r := NewRegistry()
		require.NoError(t, r.Register(blocker))
		h := HandlerFor(r, HandlerOpts{MaxRequestsInFlight: 1})

		done := make(chan *httptest.ResponseRecorder)
		go func() { done <- serve(h, http.MethodGet, "/metrics", nil) }()
		<-blocker.entered

		rec := serve(h, http.MethodGet, "/metrics", nil)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Contains(t, rec.Body.String(), "Limit of concurrent requests reached (1)")

		close(blocker.release)
		assert.Equal(t, http.StatusOK, (<-done).Code)
	})
	t.Run("timeout", func(t *testing.T) {
		blocker := &blockingCollector{entered: make(chan struct{}, 1), release: make(chan struct{})}
		defer close(blocker.release)
		r := NewRegistry()
		require.NoError(t, r.Register(blocker))
		rec := serve(HandlerFor(r, HandlerOpts{Timeout: 10 * time.Millisecond}), http.MethodGet, "/metrics", nil)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "Exceeded configured timeout of 10ms.\n", rec.Body.String())
	})
}

func TestInstrumentMetricHandler(t *testing.T) {
	r := newTestRegistry(t)
	h, err := InstrumentMetricHandler(r, HandlerFor(r, HandlerOpts{}))
	require.NoError(t, err)

	serve(h, http.MethodGet, "/metrics", nil)
	serve(h, http.MethodPost, "/metrics", nil)
	out := serve(h, http.MethodGet, "/metrics", nil).Body.String()

	assert.Contains(t, out, `promhttp_metric_handler_requests_total{code="200"} 1`)
	assert.Contains(t, out, `promhttp_metric_handler_requests_total{code="405"} 1`)
	assert.Contains(t, out, `promhttp_metric_handler_requests_total{code="503"} 0`)
	assert.Contains(t, out, "promhttp_metric_handler_requests_in_flight 1\n")

	t.Run("unwrap exposes the underlying writer", func(t *testing.T) {
		w := httptest.NewRecorder()
		assert.Same(t, w, (&statusRecorder{ResponseWriter: w}).Unwrap())
	})
	t.Run("registration conflicts", func(t *testing.T) {
		_, err := InstrumentMetricHandler(r, h)
		require.ErrorContains(t, err, "duplicate")

		conflict := NewRegistry()
		require.NoError(t, conflict.Register(NewGauge(GaugeOpts{Name: "promhttp_metric_handler_requests_in_flight"})))
		_, err = InstrumentMetricHandler(conflict, h)
		require.ErrorContains(t, err, "duplicate")
		assert.NoError(t, conflict.Register(NewCounter(CounterOpts{Name: "promhttp_metric_handler_requests_total"})), "requests counter must be unregistered on failure")
	})
}

func BenchmarkHandlerForGzip(b *testing.B) {
	r := NewRegistry()
	if err := r.Register(NewGoCollector()); err != nil {
		b.Fatal(err)
	}
	h := HandlerFor(r, HandlerOpts{})
	header := http.Header{"Accept-Encoding": {"gzip"}}
	b.ReportAllocs()
	for range b.N {
		serve(h, http.MethodGet, "/metrics", header)
	}
}
