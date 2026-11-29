package metrics

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// sample is one parsed line of an exposition.
type sample struct {
	name   string
	labels map[string]string
	value  float64
}

var sampleLine = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(\{(.*)\})? (\S+)$`)
var labelPair = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"`)

// parse reads an exposition the way a scraper would: every HELP and TYPE line well formed and before the samples of its family, every sample line well formed, nothing else. It returns the samples and the TYPE of
// each family.
func parse(t *testing.T, text string) ([]sample, map[string]string) {
	t.Helper()
	var out []sample
	types := map[string]string{}
	helps := map[string]bool{}
	if text != "" && !strings.HasSuffix(text, "\n") {
		t.Fatalf("the exposition does not end in a newline: %q", text)
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		switch {
		case line == "":
			t.Fatalf("an empty line in the exposition:\n%s", text)
		case strings.HasPrefix(line, "# HELP "):
			parts := strings.SplitN(strings.TrimPrefix(line, "# HELP "), " ", 2)
			if len(parts) != 2 || parts[1] == "" {
				t.Fatalf("a HELP line without text: %q", line)
			}
			helps[parts[0]] = true
		case strings.HasPrefix(line, "# TYPE "):
			parts := strings.Fields(strings.TrimPrefix(line, "# TYPE "))
			if len(parts) != 2 || (parts[1] != "counter" && parts[1] != "gauge" && parts[1] != "histogram") || !helps[parts[0]] {
				t.Fatalf("a bad TYPE line, or one with no HELP before it: %q", line)
			}
			types[parts[0]] = parts[1]
		case strings.HasPrefix(line, "#"):
			t.Fatalf("a comment that is neither HELP nor TYPE: %q", line)
		default:
			m := sampleLine.FindStringSubmatch(line)
			if m == nil {
				t.Fatalf("a sample line a scraper would refuse: %q", line)
			}
			v, err := parseValue(m[4])
			if err != nil {
				t.Fatalf("the value of %q: %v", line, err)
			}
			lbl := map[string]string{}
			rest := m[3]
			for _, p := range labelPair.FindAllStringSubmatch(rest, -1) {
				lbl[p[1]] = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n").Replace(p[2])
			}
			out = append(out, sample{m[1], lbl, v})
		}
	}
	return out, types
}

func parseValue(s string) (float64, error) {
	switch s {
	case "+Inf":
		return math.Inf(1), nil
	case "-Inf":
		return math.Inf(-1), nil
	case "NaN":
		return math.NaN(), nil
	}
	return strconv.ParseFloat(s, 64)
}

func scrape(t *testing.T, r *Registry) string {
	t.Helper()
	var buf bytes.Buffer
	if err := r.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func find(samples []sample, name string, want map[string]string) (float64, bool) {
	for _, s := range samples {
		if s.name != name {
			continue
		}
		ok := true
		for k, v := range want {
			if s.labels[k] != v {
				ok = false
			}
		}
		if ok {
			return s.value, true
		}
	}
	return 0, false
}

func TestCounterGaugeHistogram_AreWrittenInTheTextFormatAndReadBack(t *testing.T) {
	r := NewRegistry()
	req := r.Counter("coldmail_http_requests_total", "Requests served.", "route", "status_class")
	req.With("GET /v1/jobs", "2xx").Inc()
	req.With("GET /v1/jobs", "2xx").Add(2)
	req.With("GET /v1/jobs", "5xx").Inc()
	req.With("GET /v1/jobs", "2xx").Add(-5)         // a counter only goes up
	req.With("GET /v1/jobs", "2xx").Add(math.NaN()) // and a NaN is nothing
	g := r.Gauge("coldmail_in_flight", "In flight.")
	g.With().Set(7)
	g.With().Add(-2)
	h := r.Histogram("coldmail_http_request_duration_seconds", "Latency.", []float64{0.1, 1}, "route")
	for _, v := range []float64{0.05, 0.1, 0.5, 2, 3} {
		h.With("/").Observe(v)
	}
	h.With("/").Observe(math.NaN())

	out := scrape(t, r)
	samples, types := parse(t, out)
	if types["coldmail_http_requests_total"] != "counter" || types["coldmail_in_flight"] != "gauge" || types["coldmail_http_request_duration_seconds"] != "histogram" {
		t.Fatalf("types = %v", types)
	}
	for _, c := range []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"coldmail_http_requests_total", map[string]string{"route": "GET /v1/jobs", "status_class": "2xx"}, 3},
		{"coldmail_http_requests_total", map[string]string{"route": "GET /v1/jobs", "status_class": "5xx"}, 1},
		{"coldmail_in_flight", nil, 5},
		{"coldmail_http_request_duration_seconds_bucket", map[string]string{"route": "/", "le": "0.1"}, 2},
		{"coldmail_http_request_duration_seconds_bucket", map[string]string{"route": "/", "le": "1"}, 3},
		{"coldmail_http_request_duration_seconds_bucket", map[string]string{"route": "/", "le": "+Inf"}, 5},
		{"coldmail_http_request_duration_seconds_count", map[string]string{"route": "/"}, 5},
		{"coldmail_http_request_duration_seconds_sum", map[string]string{"route": "/"}, 5.65},
	} {
		got, ok := find(samples, c.name, c.labels)
		if !ok || math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s%v = %v (found %v), want %v\n%s", c.name, c.labels, got, ok, c.want, out)
		}
	}
	// the bucket counts are cumulative and never fall
	prev := -1.0
	for _, s := range samples {
		if s.name == "coldmail_http_request_duration_seconds_bucket" {
			if s.value < prev {
				t.Errorf("the buckets are not cumulative: %v", samples)
			}
			prev = s.value
		}
	}
	if scrape(t, r) != out {
		t.Error("two scrapes of an unchanged registry are not the same bytes")
	}
}

func TestExposition_EscapingAndSpecialValues(t *testing.T) {
	r := NewRegistry()
	r.Gauge("coldmail_odd", "A help with a back\\slash and a\nnewline.", "v").With("quote\" back\\ newline\nend").Set(1)
	sp := r.Gauge("coldmail_special", "Special values.", "k")
	sp.With("inf").Set(math.Inf(1))
	sp.With("ninf").Set(math.Inf(-1))
	sp.With("nan").Set(math.NaN())
	out := scrape(t, r)
	for _, want := range []string{
		`# HELP coldmail_odd A help with a back\\slash and a\nnewline.`,
		`coldmail_odd{v="quote\" back\\ newline\nend"} 1`,
		`coldmail_special{k="inf"} +Inf`, `coldmail_special{k="ninf"} -Inf`, `coldmail_special{k="nan"} NaN`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the exposition lacks %q:\n%s", want, out)
		}
	}
	samples, _ := parse(t, out) // a scraper reads every line
	if v, ok := find(samples, "coldmail_odd", map[string]string{"v": "quote\" back\\ newline\nend"}); !ok || v != 1 {
		t.Errorf("the escaped value did not round trip: %v", samples)
	}
}

func TestRegistration_RulesAreProgrammingErrorsThatPanic(t *testing.T) {
	r := NewRegistry()
	r.Counter("coldmail_ok_total", "ok")
	for name, fn := range map[string]func(){
		"no prefix":         func() { r.Counter("requests_total", "x") },
		"a bad character":   func() { r.Counter("coldmail_bad-name", "x") },
		"empty help":        func() { r.Counter("coldmail_nohelp", " ") },
		"a duplicate":       func() { r.Counter("coldmail_ok_total", "again") },
		"a bad label":       func() { r.Counter("coldmail_l1_total", "x", "bad-label") },
		"a reserved label":  func() { r.Counter("coldmail_l2_total", "x", "__name__") },
		"le on a histogram": func() { r.Histogram("coldmail_h1", "x", []float64{1}, "le") },
		"no buckets":        func() { r.Histogram("coldmail_h2", "x", nil) },
		"unsorted buckets":  func() { r.Histogram("coldmail_h3", "x", []float64{2, 1}) },
		"an infinite bound": func() { r.Histogram("coldmail_h4", "x", []float64{1, math.Inf(1)}) },
		"a wrong count of values": func() {
			r.Counter("coldmail_two_total", "x", "a", "b").With("only-one")
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			fn()
		}()
	}
	// the controls: `le` is a fine label of a counter, and a well formed registration does not panic
	r.Counter("coldmail_le_total", "x", "le")
	r.Histogram("coldmail_h5", "x", []float64{1, 2}, "route")
}

func TestCardinality_AFamilyFoldsPastItsLimitIntoOneOtherSeriesAndSaysSo(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("coldmail_requests_total", "x", "route")
	g := r.Gauge("coldmail_jobs", "x", "id")
	extra := 40
	for i := 0; i < MaxSeries+extra; i++ {
		c.With(fmt.Sprintf("route-%d", i)).Inc()
		g.With(fmt.Sprintf("job-%d", i)).Set(1)
	}
	samples, _ := parse(t, scrape(t, r))
	n := 0
	for _, s := range samples {
		if s.name == "coldmail_requests_total" {
			n++
		}
	}
	if n != MaxSeries+1 {
		t.Fatalf("the family holds %d series, want %d and the `other` series", n, MaxSeries)
	}
	if v, ok := find(samples, "coldmail_requests_total", map[string]string{"route": OverflowValue}); !ok || v != float64(extra) {
		t.Errorf("the other series = %v (found %v), want %d", v, ok, extra)
	}
	if v, ok := find(samples, "coldmail_metrics_series_overflow_total", map[string]string{"metric": "coldmail_requests_total"}); !ok || v != float64(extra) {
		t.Errorf("the overflow counter = %v (found %v), want %d", v, ok, extra)
	}
	if _, ok := find(samples, "coldmail_metrics_series_overflow_total", map[string]string{"metric": "coldmail_jobs"}); !ok {
		t.Error("the gauge's overflow was not counted")
	}
	// the control: a family that never reaches the limit is never folded and the overflow counter says nothing about it
	small := r.Counter("coldmail_small_total", "x", "k")
	small.With("a").Inc()
	samples, _ = parse(t, scrape(t, r))
	if _, ok := find(samples, "coldmail_small_total", map[string]string{"k": OverflowValue}); ok {
		t.Error("a small family has an `other` series")
	}
	if _, ok := find(samples, "coldmail_metrics_series_overflow_total", map[string]string{"metric": "coldmail_small_total"}); ok {
		t.Error("a small family is in the overflow counter")
	}
}

func TestCollectors_ReportAtScrapeTimeAndANastyOneCostsOnlyItself(t *testing.T) {
	r := NewRegistry()
	n := 0.0
	r.Collect(func(c *Collector) {
		n++
		c.Counter("coldmail_engine_ticks_total", "Ticks.", n)
		c.Gauge("coldmail_module_up", "Up.", 1, "module", "m1")
		c.Gauge("coldmail_module_up", "Up.", 0, "module", "m2")
		c.Gauge("coldmail_module_up", "Up.", 5, "other_label", "x") // a different label set in one family: dropped
		c.Counter("coldmail_module_up", "Up.", 5, "module", "m3")   // a different kind in one family: dropped
	})
	r.Collect(func(c *Collector) {
		c.Gauge("coldmail_half", "x", 1)
		panic("a collector with a secret in its panic: CANARY")
	})
	r.Collect(func(c *Collector) { c.Gauge("coldmail_in_flight_x", "x", 2) })
	out := scrape(t, r)
	samples, types := parse(t, out)
	if v, _ := find(samples, "coldmail_engine_ticks_total", nil); v != 1 {
		t.Errorf("the collector did not run once for this scrape: %v", v)
	}
	if v, _ := find(samples, "coldmail_engine_ticks_total", nil); v != 1 || types["coldmail_engine_ticks_total"] != "counter" {
		t.Errorf("ticks %v %v", v, types)
	}
	if _, ok := find(samples, "coldmail_module_up", map[string]string{"module": "m1"}); !ok {
		t.Error("the m1 sample is missing")
	}
	count := 0
	for _, s := range samples {
		if s.name == "coldmail_module_up" {
			count++
		}
	}
	if count != 2 {
		t.Errorf("%d module_up samples, want the two that match the first", count)
	}
	if _, ok := find(samples, "coldmail_half", nil); ok {
		t.Error("what a collector reported before its panic was kept")
	}
	if v, ok := find(samples, "coldmail_in_flight_x", nil); !ok || v != 2 {
		t.Error("a collector after the panicking one did not report")
	}
	if strings.Contains(out, "CANARY") {
		t.Error("the panic value reached the exposition")
	}
	out2 := scrape(t, r)
	samples2, _ := parse(t, out2)
	if v, _ := find(samples2, "coldmail_metrics_collector_panics_total", nil); v != 2 {
		t.Errorf("collector panics = %v after two scrapes, want 2", v)
	}
	if v, _ := find(samples2, "coldmail_engine_ticks_total", nil); v != 2 {
		t.Errorf("a counter read from elsewhere = %v on the second scrape", v)
	}
}

func TestCollector_RejectsANameOrLabelThatIsNotAMetricAsAPanicWhichTheScrapeSurvives(t *testing.T) {
	r := NewRegistry()
	r.Collect(func(c *Collector) { c.Gauge("no_prefix", "x", 1) })
	r.Collect(func(c *Collector) { c.Gauge("coldmail_ok", "x", 1, "odd") }) // pairs
	r.Collect(func(c *Collector) { c.Gauge("coldmail_fine", "x", 1) })
	samples, _ := parse(t, scrape(t, r))
	if _, ok := find(samples, "coldmail_fine", nil); !ok {
		t.Error("a bad collector took the good one down")
	}
	if _, ok := find(samples, "no_prefix", nil); ok {
		t.Error("a name with no prefix was written")
	}
	if v, _ := find(samples, "coldmail_metrics_collector_panics_total", nil); v != 2 {
		t.Errorf("collector panics = %v, want 2", v)
	}
}

func TestRouter_ServesGETMetricsAndNothingElse(t *testing.T) {
	r := NewRegistry()
	r.Counter("coldmail_x_total", "x").With().Inc()
	h := Router(r, nil)
	do := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	ok := do(http.MethodGet, "/metrics")
	if ok.Code != 200 || ok.Header().Get("Content-Type") != ContentType || !strings.Contains(ok.Body.String(), "coldmail_x_total 1") || ok.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /metrics = %d %v %q", ok.Code, ok.Header(), ok.Body.String())
	}
	head := do(http.MethodHead, "/metrics")
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Errorf("HEAD /metrics = %d with %d bytes", head.Code, head.Body.Len())
	}
	for _, p := range []string{"/", "/metrics/", "/metrics/x", "//metrics", "/Metrics", "/healthz", "/readyz", "/v1/jobs", "/session/login", "/u/token", "/debug/pprof/", "/metrics.json", "/metricsx"} {
		if rec := do(http.MethodGet, p); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "coldmail_") {
			t.Errorf("GET %s = %d %q, want a 404 with no metric", p, rec.Code, rec.Body.String())
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		rec := do(m, "/metrics")
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" || strings.Contains(rec.Body.String(), "coldmail_") {
			t.Errorf("%s /metrics = %d allow %q", m, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestRegistry_ConcurrentUseIsSafeAndLosesNothing(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("coldmail_c_total", "x", "k")
	h := r.Histogram("coldmail_h", "x", []float64{1}, "k")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				c.With("a").Inc()
				h.With("a").Observe(0.5)
				if j%100 == 0 {
					var b bytes.Buffer
					_ = r.Write(&b)
				}
			}
		}()
	}
	wg.Wait()
	samples, _ := parse(t, scrape(t, r))
	if v, _ := find(samples, "coldmail_c_total", map[string]string{"k": "a"}); v != 4000 {
		t.Errorf("counter = %v, want 4000", v)
	}
	if v, _ := find(samples, "coldmail_h_count", nil); v != 4000 {
		t.Errorf("histogram count = %v, want 4000", v)
	}
	var families []string
	for _, line := range strings.Split(scrape(t, r), "\n") {
		if strings.HasPrefix(line, "# TYPE ") {
			families = append(families, strings.Fields(line)[2])
		}
	}
	if len(families) < 3 || !sort.StringsAreSorted(families) {
		t.Errorf("the families are not in name order: %v", families)
	}
}
