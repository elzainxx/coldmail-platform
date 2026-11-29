package alerts

import (
	"context"
	"sync"
	"time"
)

// Recorder is the Notifier of the tests that look at alerts: it keeps every alert it is handed, in memory, in order, and lets a test wait for one of a kind. It does NO deduplication (a test that wants to
// count how often a condition was raised counts the raises; the dedupe is the webhook's and has its own tests) and it is never linked by the service (NewRecorder is built by tests only).
type Recorder struct {
	mu      sync.Mutex
	list    []Alert
	changed chan struct{} // closed and replaced whenever an alert arrives, so a waiter wakes without polling
}

var _ Notifier = (*Recorder)(nil)

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder { return &Recorder{changed: make(chan struct{})} }

// Notify implements Notifier. The alert's detail is copied, so a caller that reuses its map cannot change what was recorded.
func (r *Recorder) Notify(_ context.Context, a Alert) {
	if r == nil {
		return
	}
	if a.Detail != nil {
		d := make(map[string]any, len(a.Detail))
		for k, v := range a.Detail {
			d[k] = v
		}
		a.Detail = d
	}
	r.mu.Lock()
	r.list = append(r.list, a)
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
}

// All returns every alert recorded so far, oldest first (a copy).
func (r *Recorder) All() []Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Alert(nil), r.list...)
}

// ByKind returns the recorded alerts of one kind, oldest first.
func (r *Recorder) ByKind(kind string) []Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Alert
	for _, a := range r.list {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

// Len is the number of alerts recorded.
func (r *Recorder) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.list)
}

// Wait returns the first alert of the kind (recorded already, or arriving within timeout) and true, or false when none came. It does not consume anything: ByKind still lists it.
func (r *Recorder) Wait(kind string, timeout time.Duration) (Alert, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		for _, a := range r.list {
			if a.Kind == kind {
				r.mu.Unlock()
				return a, true
			}
		}
		ch := r.changed
		r.mu.Unlock()
		select {
		case <-ch:
		case <-deadline.C:
			return Alert{}, false
		}
	}
}
