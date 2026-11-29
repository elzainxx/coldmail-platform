package metrics

import (
	"bytes"
	"log/slog"
	"net/http"
)

// Path is the one path the metrics listener serves.
const Path = "/metrics"

// Router is the handler of the PRIVATE metrics listener (PLATFORM_METRICS_ADDR). It serves `GET /metrics` (and `HEAD`) and NOTHING else: every other path is a 404, every other method on the path a 405 with an Allow
// header, and it has no authentication because it is meant for a private network only (Docs/operations-metrics.md says so, and that no proxy in front of the public listener may ever route to it). It is a separate
// handler from the public one on purpose: the public router has no `/metrics` and this one has no other route, and a test of each holds the other out.
//
// The body is gathered before anything is written, so a scrape that fails halfway is a 500 and never a truncated 200. A log line is written only for a failure, never per scrape (a scraper calls every few seconds).
func Router(reg *Registry, log *slog.Logger) http.Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != Path {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var buf bytes.Buffer
		if err := reg.Write(&buf); err != nil {
			log.Error("the metrics could not be written", "error", err.Error())
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		h.Set("Content-Type", ContentType)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(buf.Bytes())
	})
}
