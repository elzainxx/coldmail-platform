package api

import (
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// THE CAP ON BIG UPLOADS IN FLIGHT (Phase 8, chunk B4; Docs/security-review.md, SR-10). A list is read into memory while it arrives: a create or an import may carry up to 64 MiB (maxCreateBody), and the
// rows it becomes are a few times the size of the bytes. The per-user rate limit says how OFTEN a user may ask, not how many of these are in the process at once, so a single signed-in user (or a script
// that went wrong) could hold enough of them to run the process out of memory and take every other user down with it. The cap is on the whole process: at most MaxConcurrentUploads requests with a body of
// more than smallUpload bytes are being read at any moment; the next one is told to wait (`429 rate_limited`, `Retry-After`), reads nothing and holds nothing. A request whose length is declared and small
// (and every request that is not a create or an import) never meets the cap.

// DefaultMaxConcurrentUploads is the cap unless the dial says otherwise (PLATFORM_MAX_CONCURRENT_UPLOADS): two 64 MiB lists in memory at once fit the production container's limit with room for the rest.
const DefaultMaxConcurrentUploads = 2

// smallUpload is the size at or under which a body is not one of the heavy ones: a list of a few thousand rows and every other JSON body of the API.
const smallUpload = 1 << 20

// uploadRetryAfter is what a refused upload is told to wait: a big list takes seconds to arrive.
const uploadRetryAfter = 5 * time.Second

// takeUpload takes a slot for the request when it needs one. It returns the function that gives the slot back (call it when the body has been read and the request is done) and true; or writes the 429 and
// returns false. A request with a declared length of smallUpload or less takes nothing.
func (a *API) takeUpload(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	if a.uploads == nil || (r.ContentLength >= 0 && r.ContentLength <= smallUpload) {
		return func() {}, true
	}
	select {
	case a.uploads <- struct{}{}:
		return func() { <-a.uploads }, true
	default:
		ratelimit.Reject(w, r, ratelimit.Decision{RetryAfter: uploadRetryAfter})
		return nil, false
	}
}
