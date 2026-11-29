package jobengine

import (
	"sync"
	"time"
)

// WHERE A WALK THAT WAS CUT OFF WAS (Phase 8, chunk A1). Module 1's results listing is read from its first page at every look (Observe: the listing of a job is believed only when it is read whole and equals the
// module's own totals). A job of 100,000 rows is a hundred pages of a thousand rows; each page is fetched from the module, checked, and recorded in one transaction of the store (a page whose items are all
// recorded already still costs its transaction, its checks and the listing's own page). A step is bounded by Config.StepTimeout, so a walk that needs longer than a step has can NEVER get beyond the page it
// reached: the next look starts again at page 0, spends the same time on the same pages, and is cut at the same place. (Nothing is lost by the cut: what was recorded stays recorded. Nothing is gained either.)
//
// So the engine remembers, in memory, where the last walk that was cut off had got to: the cursor of the next page to fetch and how many rows the pages before it held. The next walk of that module job
// starts there. THE RULE THAT A JOB IS BELIEVED COMPLETE ONLY WHEN THE LISTING EQUALS THE MODULE'S TOTALS IS NOT WEAKENED: the rows read before the cursor are counted with the rows read after it, so the
// total is the whole listing's; a listing that is short (a row that settled below the cursor after the first walk passed it) is not believed, and because a memory is used ONCE (it is taken out when a
// walk begins and put back only by a walk that is cut off again), the next walk after a short one starts at page 0 and finds the row. A memory that is old, or was used twice without reading a page, is
// forgotten. Nothing here is a decision: lose the memory (a restart, a new leader) and the engine does what it did before, from page 0.

const (
	walkMemoryMaxAge  = 10 * time.Minute // a memory older than this is forgotten: the module may have been restarted or the job changed under it
	walkMemoryMaxJobs = 256              // at most this many module jobs are remembered; a walk that would be the 257th starts at page 0 next time
	walkMemoryMaxMiss = 2                // a memory whose walk could not read a single page this many times in a row is forgotten (a cursor the module no longer takes)
)

// walkResume is where a walk was cut off.
type walkResume struct {
	cursor  string    // the cursor of the first page not yet recorded: the walk asks for it
	read    int       // the rows of the pages before it (every row, a repeat of an address included)
	skipped int       // of those, the repeats that were not handed over
	at      time.Time // when the memory was made
	misses  int       // how many walks that began here read no page
}

// walkMemory is the engine's memory of walks that were cut off, by the module's own id of the job. Safe for concurrent use.
type walkMemory struct {
	mu  sync.Mutex
	m   map[string]walkResume
	now func() time.Time
}

func newWalkMemory() *walkMemory { return &walkMemory{m: map[string]walkResume{}, now: time.Now} }

// take removes and returns the memory of the module job, when there is one that is not too old.
func (w *walkMemory) take(ref string) (walkResume, bool) {
	if w == nil {
		return walkResume{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r, ok := w.m[ref]
	if !ok {
		return walkResume{}, false
	}
	delete(w.m, ref)
	if w.now().Sub(r.at) > walkMemoryMaxAge {
		return walkResume{}, false
	}
	return r, true
}

// put remembers where a walk was cut off. A memory that has missed too often is not kept.
func (w *walkMemory) put(ref string, r walkResume) {
	if w == nil || r.misses >= walkMemoryMaxMiss {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.m) >= walkMemoryMaxJobs {
		for k, v := range w.m { // forget what is too old; if nothing is, this one is not remembered
			if w.now().Sub(v.at) > walkMemoryMaxAge {
				delete(w.m, k)
			}
		}
		if _, replacing := w.m[ref]; !replacing && len(w.m) >= walkMemoryMaxJobs {
			return
		}
	}
	r.at = w.now()
	w.m[ref] = r
}

// size is how many module jobs are remembered (for the tests).
func (w *walkMemory) size() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.m)
}
