package prometheus

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const contentType string = "text/plain; version=0.0.4; charset=utf-8"

// HandlerOpts configures HandlerFor; the zero value is a valid default.
type HandlerOpts struct {
	// DisableCompression turns off gzip even when the scraper accepts it.
	DisableCompression bool
	// MaxRequestsInFlight caps concurrent scrapes; excess ones get 503. Zero
	// or less means no limit.
	MaxRequestsInFlight int
	// Timeout caps the response time; slower scrapes get 503. Zero or less
	// means no timeout.
	Timeout time.Duration
}

var gzipPool = sync.Pool{New: func() any { return gzip.NewWriter(nil) }}

// HandlerFor serves reg in the text exposition format for GET and HEAD;
// other methods get 405. Repeated name[] query parameters limit the output to
// those metric families.
func HandlerFor(reg *Registry, opts HandlerOpts) http.Handler {
	var inFlight chan struct{}
	if opts.MaxRequestsInFlight > 0 {
		inFlight = make(chan struct{}, opts.MaxRequestsInFlight)
	}

	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if inFlight != nil {
			select {
			case inFlight <- struct{}{}:
				defer func() { <-inFlight }()
			default:
				http.Error(w, fmt.Sprintf("Limit of concurrent requests reached (%d), try again later.", opts.MaxRequestsInFlight), http.StatusServiceUnavailable)
				return
			}
		}

		fams := reg.gather()
		if names := req.URL.Query()["name[]"]; len(names) > 0 {
			fams = slices.DeleteFunc(fams, func(f metricFamily) bool { return !slices.Contains(names, f.fqName) })
		}

		w.Header().Set("Content-Type", contentType)
		var out io.Writer = w
		var gz *gzip.Writer
		if !opts.DisableCompression {
			w.Header().Add("Vary", "Accept-Encoding")
			if acceptsGzip(req.Header.Get("Accept-Encoding")) {
				w.Header().Set("Content-Encoding", "gzip")
				gz = gzipPool.Get().(*gzip.Writer)
				gz.Reset(w)
				out = gz
			}
		}

		err := writeFamilies(out, fams)
		if gz != nil {
			err = errors.Join(err, gz.Close())
			gzipPool.Put(gz)
		}
		if err != nil {
			slog.WarnContext(req.Context(), "prometheus: serve metrics", "error", err)
		}
	})

	if opts.Timeout > 0 {
		h = http.TimeoutHandler(h, opts.Timeout, fmt.Sprintf("Exceeded configured timeout of %v.\n", opts.Timeout))
	}
	return h
}

// acceptsGzip reports whether an Accept-Encoding header allows gzip, honoring
// an explicit q=0 refusal.
func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(part, ";")
		if strings.TrimSpace(coding) != "gzip" {
			continue
		}
		q, ok := strings.CutPrefix(strings.TrimSpace(params), "q=")
		if !ok {
			return true
		}
		v, err := strconv.ParseFloat(q, 64)
		return err == nil && v > 0
	}
	return false
}

// InstrumentMetricHandler registers promhttp_metric_handler_requests_total
// and promhttp_metric_handler_requests_in_flight in reg and returns handler
// wrapped to update them.
func InstrumentMetricHandler(reg *Registry, handler http.Handler) (http.Handler, error) {
	requests := NewCounterVec(CounterOpts{
		Name: "promhttp_metric_handler_requests_total",
		Help: "Total number of scrapes by HTTP status code.",
	}, []string{"code"})
	inFlight := NewGauge(GaugeOpts{
		Name: "promhttp_metric_handler_requests_in_flight",
		Help: "Current number of scrapes being served.",
	})
	if err := reg.Register(requests); err != nil {
		return nil, err
	}
	if err := reg.Register(inFlight); err != nil {
		reg.Unregister(requests)
		return nil, err
	}
	// Pre-create the common codes so they read 0 before the first scrape.
	// A single valid ASCII label value cannot fail.
	for _, code := range []string{"200", "500", "503"} {
		_, _ = requests.GetMetricWithLabelValues(code)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		inFlight.Inc()
		defer inFlight.Dec()
		rec := &statusRecorder{
			ResponseWriter: w,
			code:           http.StatusOK,
		}
		handler.ServeHTTP(rec, req)
		c, _ := requests.GetMetricWithLabelValues(strconv.Itoa(rec.code))
		c.Inc()
	}), nil
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
