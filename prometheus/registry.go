package prometheus

import (
	"fmt"
	"io"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Registry holds registered metrics and renders them in the Prometheus text
// exposition format.
type Registry struct {
	mu            sync.Mutex
	registrations []registration
	names         map[string]struct{}
}

type registration struct {
	value any
	col   collector
}

// NewRegistry creates an empty Registry.
func NewRegistry() *Registry {
	return &Registry{names: make(map[string]struct{})}
}

// Register adds a metric created by this package or a custom Collector. It
// returns an error for an invalid metric or label name, a label value that is
// not valid UTF-8, or a series name that is already taken, including the
// _bucket, _sum, and _count series of a histogram. A Collector whose Describe
// sends nothing is not checked.
func (r *Registry) Register(c any) error {
	col, ok := c.(collector)
	if !ok {
		custom, isCollector := c.(Collector)
		if !isCollector {
			return fmt.Errorf("prometheus: value of type %T is not a registrable metric", c)
		}
		col = &customCollector{c: custom}
	}
	var names []string
	for _, d := range col.describe() {
		if err := d.validate(); err != nil {
			return err
		}
		names = append(names, d.seriesNames()...)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for i, name := range names {
		if _, dup := r.names[name]; dup || slices.Contains(names[:i], name) {
			return fmt.Errorf("prometheus: duplicate metric %q", name)
		}
	}
	for _, name := range names {
		r.names[name] = struct{}{}
	}
	r.registrations = append(r.registrations, registration{
		value: c,
		col:   col,
	})
	return nil
}

// Unregister removes a metric or Collector added with Register and reports
// whether it was registered. It matches the exact value passed to Register, so
// a Collector of a non-comparable type cannot be unregistered.
func (r *Registry) Unregister(c any) bool {
	if c == nil || !reflect.TypeOf(c).Comparable() {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.registrations, func(reg registration) bool { return reg.value == c })
	if i < 0 {
		return false
	}
	for _, d := range r.registrations[i].col.describe() {
		for _, name := range d.seriesNames() {
			delete(r.names, name)
		}
	}
	r.registrations = slices.Delete(r.registrations, i, i+1)
	return true
}

// Write renders all registered metric families, sorted by name.
func (r *Registry) Write(w io.Writer) error {
	return writeFamilies(w, r.gather())
}

func (r *Registry) gather() []metricFamily {
	r.mu.Lock()
	registrations := slices.Clone(r.registrations)
	r.mu.Unlock()

	var fams []metricFamily
	for _, reg := range registrations {
		fams = append(fams, reg.col.collect()...)
	}
	slices.SortStableFunc(fams, func(a, b metricFamily) int { return strings.Compare(a.fqName, b.fqName) })
	// An unchecked Collector can emit a name another registration owns; a
	// repeated family would make Prometheus reject the whole scrape.
	return slices.CompactFunc(fams, func(a, b metricFamily) bool {
		if a.fqName != b.fqName {
			return false
		}
		slog.Warn("prometheus: metric family collected twice, later one dropped", "metric", b.fqName)
		return true
	})
}

func writeFamilies(w io.Writer, fams []metricFamily) error {
	var b strings.Builder
	for _, fam := range fams {
		writeFamily(&b, fam)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("prometheus: write metrics: %w", err)
	}
	return nil
}

var (
	helpEscaper       = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelValueEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
)

func writeFamily(b *strings.Builder, fam metricFamily) {
	if fam.help != "" {
		fmt.Fprintf(b, "# HELP %s %s\n", fam.fqName, helpEscaper.Replace(fam.help))
	}
	fmt.Fprintf(b, "# TYPE %s %s\n", fam.fqName, fam.typ)
	for _, s := range fam.samples {
		b.WriteString(s.name)
		if len(s.labels) > 0 {
			b.WriteByte('{')
			for i, l := range s.labels {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(l.name)
				b.WriteString(`="`)
				labelValueEscaper.WriteString(b, l.value)
				b.WriteByte('"')
			}
			b.WriteByte('}')
		}
		b.WriteByte(' ')
		b.WriteString(formatFloat(s.value))
		if !s.timestamp.IsZero() {
			b.WriteByte(' ')
			b.WriteString(strconv.FormatInt(s.timestamp.UnixMilli(), 10))
		}
		b.WriteByte('\n')
	}
}

func formatFloat(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case math.IsNaN(v):
		return "NaN"
	default:
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
}
