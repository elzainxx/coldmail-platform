// Package metrics is the platform's own small metrics registry and the Prometheus text exposition of it (Phase 8, chunk B2; Docs/operations-metrics.md). It has no dependency outside the standard library: a counter, a
// gauge and a histogram, each a family of series told apart by label values, and collectors, which are functions run at every scrape that report what the process already counts elsewhere (the job engine's
// statistics, the alert engine's, the database pool).
//
// THE RULES THE REGISTRY KEEPS BY CONSTRUCTION:
//
//   - every metric name starts with `coldmail_` and is a valid Prometheus name; a label name is a valid one and is not reserved (`le` on a histogram, anything starting `__`). A name or a label that breaks a rule is a
//     programming error and panics at registration, which is at start-up, never at a scrape.
//   - THE CARDINALITY IS BOUNDED. A label value must come from a closed set (a route pattern, a status class, a module id, an alert kind); nothing a client sends, no id of a job or a user, no address may be one. As the
//     second wall, a family holds at most MaxSeries series: a sample that would need one more is folded into a single `other` series (every label value `other`) and counted in
//     `coldmail_metrics_series_overflow_total{metric}`, so a label that was wrongly given user data costs a counter that rises and not a scrape that grows without limit.
//   - a collector that panics costs that scrape its samples and is counted (`coldmail_metrics_collector_panics_total`, written by the scrape that saw it); it never takes the endpoint down.
package metrics

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Prefix is what every metric name starts with.
const Prefix = "coldmail_"

// MaxSeries is the most series one family holds; see the package comment.
const MaxSeries = 1000

// panicsName is the counter of the collectors that panicked; the registry writes it itself, after the collectors have run.
const panicsName = Prefix + "metrics_collector_panics_total"

// OverflowValue is the label value of the series that holds everything past MaxSeries.
const OverflowValue = "other"

var (
	nameRE  = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// Kinds of family, as the exposition's TYPE line spells them.
const (
	kindCounter   = "counter"
	kindGauge     = "gauge"
	kindHistogram = "histogram"
)

// Registry holds the families and the collectors of one process. The zero value is not usable: build one with NewRegistry. It is safe for concurrent use.
type Registry struct {
	mu         sync.Mutex
	families   map[string]*family
	collectors []func(*Collector)
	panics     atomic.Uint64
	overflow   *CounterVec
}

// NewRegistry returns an empty registry that already holds its own two bookkeeping metrics (the overflow counter and the collector panics, see the package comment).
func NewRegistry() *Registry {
	r := &Registry{families: map[string]*family{}}
	r.overflow = r.Counter(Prefix+"metrics_series_overflow_total", "Times a sample was folded into the `other` series because its family had reached its limit of series: a label was given values that are not a closed set.", "metric")
	r.overflow.f.noOverflowCount = true // the overflow counter cannot overflow into itself
	return r
}

type family struct {
	name, help, kind string
	labels           []string
	buckets          []float64 // upper bounds of a histogram, ascending, without +Inf

	reg             *Registry
	noOverflowCount bool

	mu     sync.Mutex
	series map[string]*series
}

type series struct {
	values []string
	v      float64  // counter and gauge
	counts []uint64 // histogram: the count of observations <= each bucket, NOT cumulative (the exposition accumulates)
	sum    float64  // histogram
	n      uint64   // histogram
}

func (r *Registry) register(name, help, kind string, labels []string, buckets []float64) *family {
	if !strings.HasPrefix(name, Prefix) || !nameRE.MatchString(name) {
		panic(fmt.Sprintf("metrics: %q is not a valid metric name starting with %q", name, Prefix))
	}
	if strings.TrimSpace(help) == "" {
		panic(fmt.Sprintf("metrics: %s has no help text", name))
	}
	for _, l := range labels {
		if !labelRE.MatchString(l) || strings.HasPrefix(l, "__") || kind == kindHistogram && l == "le" {
			panic(fmt.Sprintf("metrics: %s: %q is not a usable label name", name, l))
		}
	}
	if kind == kindHistogram {
		if len(buckets) == 0 {
			panic(fmt.Sprintf("metrics: %s has no buckets", name))
		}
		for i, b := range buckets {
			if math.IsNaN(b) || math.IsInf(b, 0) || i > 0 && b <= buckets[i-1] {
				panic(fmt.Sprintf("metrics: %s: the buckets must be finite and strictly ascending", name))
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.families[name]; dup {
		panic(fmt.Sprintf("metrics: %s is registered twice", name))
	}
	f := &family{name: name, help: help, kind: kind, labels: append([]string(nil), labels...), buckets: append([]float64(nil), buckets...), reg: r, series: map[string]*series{}}
	r.families[name] = f
	return f
}

// Collect adds a scrape-time collector: a function that reports samples through the Collector it is given. It runs at every scrape, on the scraper's goroutine, and must not block for long.
func (r *Registry) Collect(fn func(*Collector)) {
	r.mu.Lock()
	r.collectors = append(r.collectors, fn)
	r.mu.Unlock()
}

// key joins label values into a map key (a unit separator no label value holds in practice; two different value lists never share a key because the count of values is fixed per family).
func key(values []string) string { return strings.Join(values, "\x1f") }

// with finds or makes the series of the given label values. It folds a new series into the overflow series when the family is full.
func (f *family) with(values []string) *series {
	if len(values) != len(f.labels) {
		panic(fmt.Sprintf("metrics: %s takes %d label values, got %d", f.name, len(f.labels), len(values)))
	}
	s, folded := f.find(values)
	if folded && !f.noOverflowCount && f.reg != nil && f.reg.overflow != nil {
		f.reg.overflow.With(f.name).Inc()
	}
	return s
}

func (f *family) find(values []string) (s *series, folded bool) {
	k := key(values)
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.series[k]; ok {
		return s, false
	}
	if len(f.series) >= MaxSeries {
		over := make([]string, len(f.labels))
		for i := range over {
			over[i] = OverflowValue
		}
		ok := key(over)
		s, found := f.series[ok]
		if !found {
			s = f.newSeries(over)
			f.series[ok] = s
		}
		return s, true
	}
	s = f.newSeries(append([]string(nil), values...))
	f.series[k] = s
	return s, false
}

func (f *family) newSeries(values []string) *series {
	s := &series{values: values}
	if f.kind == kindHistogram {
		s.counts = make([]uint64, len(f.buckets))
	}
	return s
}

// ---- counters --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// CounterVec is a family of counters.
type CounterVec struct{ f *family }

// Counter registers a family of counters. The name should end in `_total`.
func (r *Registry) Counter(name, help string, labels ...string) *CounterVec {
	return &CounterVec{f: r.register(name, help, kindCounter, labels, nil)}
}

// Counter is one counter.
type Counter struct {
	f *family
	s *series
}

// With returns the counter of the label values (one per label name, in order).
func (c *CounterVec) With(values ...string) Counter { return Counter{f: c.f, s: c.f.with(values)} }

// Inc adds one.
func (c Counter) Inc() { c.Add(1) }

// Add adds v; a negative or NaN v is ignored (a counter only goes up).
func (c Counter) Add(v float64) {
	if v < 0 || math.IsNaN(v) {
		return
	}
	c.f.mu.Lock()
	c.s.v += v
	c.f.mu.Unlock()
}

// ---- gauges ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// GaugeVec is a family of gauges.
type GaugeVec struct{ f *family }

// Gauge registers a family of gauges.
func (r *Registry) Gauge(name, help string, labels ...string) *GaugeVec {
	return &GaugeVec{f: r.register(name, help, kindGauge, labels, nil)}
}

// Gauge is one gauge.
type Gauge struct {
	f *family
	s *series
}

// With returns the gauge of the label values.
func (g *GaugeVec) With(values ...string) Gauge { return Gauge{f: g.f, s: g.f.with(values)} }

// Set sets the value.
func (g Gauge) Set(v float64) {
	g.f.mu.Lock()
	g.s.v = v
	g.f.mu.Unlock()
}

// Add adds v (which may be negative).
func (g Gauge) Add(v float64) {
	g.f.mu.Lock()
	g.s.v += v
	g.f.mu.Unlock()
}

// ---- histograms ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// HistogramVec is a family of histograms.
type HistogramVec struct{ f *family }

// Histogram registers a family of histograms with the given upper bounds (finite, strictly ascending; the `+Inf` bucket is implied).
func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) *HistogramVec {
	return &HistogramVec{f: r.register(name, help, kindHistogram, labels, buckets)}
}

// Histogram is one histogram.
type Histogram struct {
	f *family
	s *series
}

// With returns the histogram of the label values.
func (h *HistogramVec) With(values ...string) Histogram {
	return Histogram{f: h.f, s: h.f.with(values)}
}

// Observe records one observation; a NaN is ignored.
func (h Histogram) Observe(v float64) {
	if math.IsNaN(v) {
		return
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	for i, b := range h.f.buckets {
		if v <= b {
			h.s.counts[i]++
			break
		}
	}
	h.s.sum += v
	h.s.n++
}

// ---- scrape-time collectors ------------------------------------------------------------------------------------------------------------------------------------------------------------------

// Collector is what a scrape-time collector reports its samples through. A family is named by its first sample; every later sample of the same name must be of the same kind and with the same label names, or it is
// dropped (a collector is code of this repository: the tests of each hold it to that).
type Collector struct {
	fams map[string]*family
}

func (c *Collector) add(kind, name, help string, value float64, kv []string) {
	if len(kv)%2 != 0 {
		panic("metrics: a collector sample takes label names and values in pairs")
	}
	names := make([]string, 0, len(kv)/2)
	values := make([]string, 0, len(kv)/2)
	for i := 0; i < len(kv); i += 2 {
		names, values = append(names, kv[i]), append(values, kv[i+1])
	}
	f, ok := c.fams[name]
	if !ok {
		if !strings.HasPrefix(name, Prefix) || !nameRE.MatchString(name) {
			panic(fmt.Sprintf("metrics: %q is not a valid metric name starting with %q", name, Prefix))
		}
		for _, l := range names {
			if !labelRE.MatchString(l) || strings.HasPrefix(l, "__") {
				panic(fmt.Sprintf("metrics: %s: %q is not a usable label name", name, l))
			}
		}
		f = &family{name: name, help: help, kind: kind, labels: names, series: map[string]*series{}}
		c.fams[name] = f
	}
	if f.kind != kind || !equalStrings(f.labels, names) {
		return // a sample that does not match its family is dropped
	}
	if len(f.series) >= MaxSeries {
		return
	}
	f.series[key(values)] = &series{values: values, v: value}
}

// Gauge reports a gauge sample; labels are name, value pairs.
func (c *Collector) Gauge(name, help string, value float64, labels ...string) {
	c.add(kindGauge, name, help, value, labels)
}

// Counter reports a counter sample (a value that only goes up, read from somewhere else); labels are name, value pairs.
func (c *Collector) Counter(name, help string, value float64, labels ...string) {
	c.add(kindCounter, name, help, value, labels)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// snapshot is every family of one scrape, sorted by name, each with its series sorted by their label values.
type snapshotFamily struct {
	name, help, kind string
	labels           []string
	buckets          []float64
	series           []series
}

// gather runs the collectors and copies the families.
func (r *Registry) gather() []snapshotFamily {
	r.mu.Lock()
	static := make([]*family, 0, len(r.families))
	for _, f := range r.families {
		static = append(static, f)
	}
	collectors := slices.Clone(r.collectors)
	r.mu.Unlock()

	var out []snapshotFamily
	taken := map[string]bool{}
	for _, f := range static {
		f.mu.Lock()
		sf := snapshotFamily{name: f.name, help: f.help, kind: f.kind, labels: f.labels, buckets: f.buckets}
		for _, s := range f.series {
			cp := *s
			cp.counts = append([]uint64(nil), s.counts...)
			sf.series = append(sf.series, cp)
		}
		f.mu.Unlock()
		taken[f.name] = true
		out = append(out, sf)
	}
	for _, fn := range collectors {
		c := &Collector{fams: map[string]*family{}}
		func() {
			defer func() {
				if recover() != nil {
					r.panics.Add(1)
					c = &Collector{fams: map[string]*family{}} // what it reported before the panic is dropped: a half report is a lie
				}
			}()
			fn(c)
		}()
		for name, f := range c.fams {
			if taken[name] {
				continue // two sources of one name: the first wins, the second is dropped
			}
			taken[name] = true
			sf := snapshotFamily{name: f.name, help: f.help, kind: f.kind, labels: f.labels}
			for _, s := range f.series {
				sf.series = append(sf.series, *s)
			}
			out = append(out, sf)
		}
	}
	// the collectors' own failures, counted by now, are reported last so that the scrape that saw them says so
	out = append(out, snapshotFamily{name: panicsName, help: "Scrape-time collectors that panicked since the process started.", kind: kindCounter, series: []series{{v: float64(r.panics.Load())}}})
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	for i := range out {
		ss := out[i].series
		sort.Slice(ss, func(a, b int) bool { return key(ss[a].values) < key(ss[b].values) })
	}
	return out
}
