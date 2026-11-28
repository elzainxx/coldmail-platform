package adminapi

// CONTENT VIEWS (Phase 7, C6; Docs/phase-7-spec.md, decision 11): the addresses and outcomes of a job's rows, its template, and the message rendered for one recipient. The handlers decode and encode and
// nothing else: the store writes the audit row FIRST, in the transaction that reads the content, and when it cannot the store returns ErrAuditUnavailable and no content at all, which classify answers as
// 503 `audit_unavailable`. A body is built only from a store's SUCCESS: an error path has no variable that holds a byte of content to leave in the response. Every answer carries `Cache-Control: no-store`
// (the middleware sets it before any handler runs), so no proxy or browser keeps an address or a template.

import (
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

type jobItemView struct {
	Ordinal  int     `json:"ordinal"`
	Email    string  `json:"email"`
	Outcome  string  `json:"outcome"`
	Charge   *string `json:"charge"`   // the unit charged; null when nothing was charged
	Decision *string `json:"decision"` // the charge table's word (charge, free, unmapped); null while the row has no result yet
}

// GET /v1/admin/jobs/{id}/items?cursor=&limit=  (a content view: one audit row per page, written first)
func (a *API) jobItems(w http.ResponseWriter, r *http.Request, p principal) {
	if !a.jobQueryParams(w, r, "cursor", "limit") {
		return
	}
	id, ok := a.pathJobID(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	page, err := a.jobViews().JobItems(r.Context(), p.AdminID, id, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]jobItemView, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, jobItemView{Ordinal: it.Ordinal, Email: it.Email, Outcome: it.Outcome, Charge: jobStrOrNil(it.Charge), Decision: jobStrOrNil(it.Decision)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": page.NextCursor})
}

type contentWindowView struct {
	Open      bool       `json:"open"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type jobTemplateView struct {
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text"`
}

// GET /v1/admin/jobs/{id}/content  (a content view: one audit row, written first)
func (a *API) jobContent(w http.ResponseWriter, r *http.Request, p principal) {
	if !a.jobQueryParams(w, r) {
		return
	}
	id, ok := a.pathJobID(w, r)
	if !ok {
		return
	}
	c, err := a.jobViews().JobContent(r.Context(), p.AdminID, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var tpl *jobTemplateView
	if c.Template != nil {
		tpl = &jobTemplateView{Subject: c.Template.Subject, HTML: c.Template.HTML, Text: c.Template.Text}
	}
	names := c.MergeFields
	if names == nil {
		names = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"window": contentWindowView{Open: c.Open, ExpiresAt: a.windowEnd(c)}, "template": tpl, "merge_fields": names})
}

// windowEnd is when the window of a job's content closes (or closed): the moment the retention cleared it, else the end of the job plus the retention dial. nil for a job that carries no template, a job that
// has not ended (its window has no end yet) and a service that was not told the dial.
func (a *API) windowEnd(c admin.JobContentView) *time.Time {
	switch {
	case !c.HasTemplate:
		return nil
	case c.ClearedAt != nil:
		return c.ClearedAt
	case c.FinishedAt != nil && a.deps.ContentRetention > 0:
		end := c.FinishedAt.Add(a.deps.ContentRetention).UTC()
		return &end
	}
	return nil
}

var ordinalInPath = regexp.MustCompile(`^[0-9]{1,10}$`)

// GET /v1/admin/jobs/{id}/items/{ordinal}/message  (a content view: one audit row, written first)
func (a *API) jobMessage(w http.ResponseWriter, r *http.Request, p principal) {
	if !a.jobQueryParams(w, r) {
		return
	}
	id, ok := a.pathJobID(w, r)
	if !ok {
		return
	}
	raw := r.PathValue("ordinal")
	n, err := strconv.Atoi(raw)
	if !ordinalInPath.MatchString(raw) || err != nil || n < 1 { // not a position of any job: a 404 as for a row nobody has
		a.reply(w, r, codeNotFound)
		return
	}
	m, err := a.jobViews().JobMessage(r.Context(), p.AdminID, id, n)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if !m.Open {
		writeJSON(w, http.StatusOK, map[string]any{"open": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"open": true, "subject": m.Subject, "html": m.HTML, "text": m.Text})
}
