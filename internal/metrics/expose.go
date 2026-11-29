package metrics

import (
	"bufio"
	"io"
	"math"
	"strconv"
	"strings"
)

// ContentType is the media type of the Prometheus text exposition format, version 0.0.4.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// Write gathers every family (running the collectors) and writes them in the Prometheus text exposition format: for each family a HELP line, a TYPE line and its samples, families in name order and the samples of a
// family in label order, so two scrapes of an unchanged process are the same bytes. A histogram is written as its cumulative `_bucket` samples (the last one `le="+Inf"`), `_sum` and `_count`.
func (r *Registry) Write(w io.Writer) error {
	bw := bufio.NewWriter(w)
	for _, f := range r.gather() {
		if len(f.series) == 0 {
			continue // a family with no sample has nothing to say (a TYPE line with no samples is noise)
		}
		bw.WriteString("# HELP " + f.name + " " + escapeHelp(f.help) + "\n")
		bw.WriteString("# TYPE " + f.name + " " + f.kind + "\n")
		for _, s := range f.series {
			if f.kind == kindHistogram {
				var cum uint64
				for i, b := range f.buckets {
					cum += s.counts[i]
					writeSample(bw, f.name+"_bucket", f.labels, s.values, "le", formatFloat(b), float64(cum))
				}
				writeSample(bw, f.name+"_bucket", f.labels, s.values, "le", "+Inf", float64(s.n))
				writeSample(bw, f.name+"_sum", f.labels, s.values, "", "", s.sum)
				writeSample(bw, f.name+"_count", f.labels, s.values, "", "", float64(s.n))
				continue
			}
			writeSample(bw, f.name, f.labels, s.values, "", "", s.v)
		}
	}
	return bw.Flush()
}

// writeSample writes `name{a="1",b="2",extra="x"} value`; extraName is "" for none.
func writeSample(w *bufio.Writer, name string, labels, values []string, extraName, extraValue string, v float64) {
	w.WriteString(name)
	if len(labels) > 0 || extraName != "" {
		w.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				w.WriteByte(',')
			}
			w.WriteString(l + `="` + escapeLabel(values[i]) + `"`)
		}
		if extraName != "" {
			if len(labels) > 0 {
				w.WriteByte(',')
			}
			w.WriteString(extraName + `="` + escapeLabel(extraValue) + `"`)
		}
		w.WriteByte('}')
	}
	w.WriteByte(' ')
	w.WriteString(formatFloat(v))
	w.WriteByte('\n')
}

// formatFloat is a sample value: Go's shortest form, with the three special values spelled the way the format spells them.
func formatFloat(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case v == math.Trunc(v) && math.Abs(v) < 1e15:
		return strconv.FormatFloat(v, 'f', -1, 64) // a whole number is written as one (1935814089, not 1.935814089e+09): a person grepping a scrape reads it, and a scraper parses both
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
)

func escapeHelp(s string) string  { return helpEscaper.Replace(s) }
func escapeLabel(s string) string { return labelEscaper.Replace(s) }
