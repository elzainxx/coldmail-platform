package adminapi

// THE AUDIT LOG (Phase 7): GET /v1/admin/audit (a page, as JSON) and GET /v1/admin/audit.csv (the whole of what a filter matches, streamed). There is NO route that writes, changes or deletes an audit row: the log is
// append-only in the database, and the only way a row is added is an admin action's own store method. A test holds the route table to that (no route under /audit other than these two GETs).

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/csvsafe"
)

// auditFilter reads ?admin_id=&user_id=&action=&entry_type=&from=&to= (the store judges the words; the two instants are RFC 3339 here).
func (a *API) auditFilter(w http.ResponseWriter, r *http.Request) (admin.AuditFilter, bool) {
	q := r.URL.Query()
	f := admin.AuditFilter{AdminID: q.Get("admin_id"), UserID: q.Get("user_id"), Action: q.Get("action"), EntryType: q.Get("entry_type")}
	for _, p := range []struct {
		name string
		into **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if s := q.Get(p.name); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				a.reply(w, r, codeValidationFailed, "field", p.name, "why", "not_a_time")
				return admin.AuditFilter{}, false
			}
			*p.into = &t
		}
	}
	return f, true
}

// GET /v1/admin/audit
func (a *API) searchAudit(w http.ResponseWriter, r *http.Request, p principal) {
	f, ok := a.auditFilter(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	entries, next, err := a.ua().SearchAudit(r.Context(), p.AdminID, f, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": orEmpty(entries), "next_cursor": next})
}

// auditCSVHeader is the first line of audit.csv: the columns, in this order.
var auditCSVHeader = []string{"id", "created_at", "admin", "entry_type", "action", "target_type", "target_id", "target_user", "reason", "details"}

// csvWriteWindow is how long one page of the CSV may take to reach a slow reader.
const csvWriteWindow = time.Minute

// auditAddressLike finds something that looks like an address in an error text, so that a log line about a failed stream never carries one.
var auditAddressLike = regexp.MustCompile(`[^\s@]+@[^\s@]+`)

// GET /v1/admin/audit.csv: the export is an action (the store commits an `audit.export` row BEFORE the first row is read; if that fails nothing is streamed and the answer is the ordinary error). Every cell goes
// through internal/csvsafe (a reason that starts with = + - @ cannot become a formula in a spreadsheet). The store reads a page at a time and the response is flushed after each, so memory does not depend on the
// size of the log. A failure after the first byte cannot be told to the client any more; the connection is aborted, so the file never looks complete (as results.csv does).
func (a *API) auditCSV(w http.ResponseWriter, r *http.Request, p principal) {
	f, ok := a.auditFilter(w, r)
	if !ok {
		return
	}
	rc := http.NewResponseController(w)
	cw := csvsafe.NewWriter(w)
	started, rows := false, 0
	start := func() error {
		h := w.Header()
		h.Set("Content-Type", "text/csv; charset=utf-8")
		h.Set("Content-Disposition", `attachment; filename="audit.csv"`)
		h.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		started = true
		_ = rc.SetWriteDeadline(time.Now().Add(csvWriteWindow))
		return cw.Write(auditCSVHeader)
	}
	flush := func() error {
		cw.Flush()
		if err := cw.Error(); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		_ = rc.SetWriteDeadline(time.Now().Add(csvWriteWindow))
		return nil
	}
	err := a.ua().ExportAudit(r.Context(), p.AdminID, f, func(e admin.AuditEntry) error {
		if !started {
			if err := start(); err != nil {
				return err
			}
		}
		target := ""
		if e.TargetUser != nil {
			target = e.TargetUser.Email
		}
		if err := cw.Write([]string{strconv.FormatInt(e.ID, 10), e.CreatedAt.Format(time.RFC3339Nano), e.Admin.DisplayName, e.EntryType, e.Action, e.TargetType, e.TargetID, target, e.Reason, string(e.Details)}); err != nil {
			return err
		}
		rows++
		if rows%admin.ExportPageSize == 0 { // the end of a page of the store: the client has it before the next page is read
			return flush()
		}
		return nil
	})
	if err == nil && !started { // nothing matched: the header alone is the file
		err = start()
	}
	if err == nil {
		err = flush()
	}
	if err == nil {
		return
	}
	if !started {
		a.fail(w, r, err) // nothing has been sent: the ordinary envelope
		return
	}
	if r.Context().Err() != nil {
		a.log.InfoContext(r.Context(), "audit.csv stopped: the client went away", "rows_sent", rows)
	} else {
		a.log.ErrorContext(r.Context(), "audit.csv aborted after it had started", "rows_sent", rows, "error", auditAddressLike.ReplaceAllString(err.Error(), "[address]"))
	}
	panic(http.ErrAbortHandler)
}
