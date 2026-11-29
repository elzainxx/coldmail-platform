package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/coldmail-platform/platform/internal/admin"
)

// WHAT A VIEW AS A USER READS IS AUDITED FIRST (Phase 7, the review of chunk C7: decision 11 applies to an impersonated read as it does to the admin API's own content views).
//
// Under a read-only impersonation, a GET that RETURNS A USER'S CONTENT (the template of a job, the addresses of its results, the suppression list, module 3's accounts) writes one `content_view` audit row,
// action `content.impersonated_view`, BEFORE the handler runs, and fails closed: when the row cannot be written the answer is `503 audit_unavailable` and no handler code, so no store, has run. A route that returns
// metadata (a job's status, counts and events, the settings, the balances, the user's own login address) writes nothing, as the admin API's own job metadata does not. The row is deduplicated by the database (the same
// window, route and target exactly once in five minutes, whatever the concurrency: internal/admin AuditImpersonatedView takes an advisory lock first) so that a page that polls does not flood the log.
//
// WHICH ROUTE IS WHICH is ONE table, routeViews, decided by what each route's JSON holds (read from views.go and the handlers) and held by a test: every GET route of Routes() must be in it, as content or as
// metadata, and every entry must be a GET route, so a route added to the API cannot be forgotten here. The request's route is r.Pattern, the pattern the mux matched; one that is not in the table is
// refused as an audit failure (503), never served.

// viewMetadata is the class of a GET route whose answer holds no content of the user's.
const viewMetadata = "metadata"

// The audit row's target types of the content routes.
const (
	auditJob          = "job"          // a job's template or the addresses of its results: the target id is the job
	auditSuppressions = "suppressions" // the user's suppression list: the target id is the viewed user
	auditM3Accounts   = "m3_accounts"  // module 3's sender accounts of the user (SMTP host, user name, From address and name; never a credential): the target id is the viewed user
)

// routeViews: route pattern ("METHOD /path", the strings of Routes()) -> viewMetadata, or the target type of the audit row the route writes.
var routeViews = map[string]string{
	// a job's list: ids, status, dates, counts of the preview, the NAMES of the merge fields; the template is left out of a list (viewJob(j, false)) and no address is in it
	"GET /v1/jobs": viewMetadata,
	// one job: a send job's template (subject, HTML, text, reply-to) is part of it
	"GET /v1/jobs/{id}": auditJob,
	// a job's history: kinds, statuses, the actor's kind and the lifecycle's reason words; the admin API's own job events are metadata too
	"GET /v1/jobs/{id}/events": viewMetadata,
	// the addresses of the list and what became of each
	"GET /v1/jobs/{id}/results":     auditJob,
	"GET /v1/jobs/{id}/results.csv": auditJob,
	// the user's settings (the vendor fallback opt-out), the login address the account shows, and the credits: the user's account, not what they uploaded or wrote
	"GET " + settingsPath: viewMetadata,
	"GET " + mePath:       viewMetadata,
	"GET " + balancesPath: viewMetadata,
	// the user's suppression list is addresses
	"GET " + suppressionsPath: auditSuppressions,
	// module 3's accounts: the From addresses and SMTP user names of the user's senders
	"GET " + m3AccountsPath: auditM3Accounts,
}

// codeAuditUnavailable is the answer when a content view under a window could not be put on record: nothing was shown. It is the same code the admin API gives for the same thing.
const codeAuditUnavailable = "audit_unavailable"

func init() {
	messages[codeAuditUnavailable] = "The record of this view could not be written, so nothing was shown."
}

// errAuditUnavailable is what the middleware answers through classify when the audit row of a content view cannot be written (or the route is not in the table).
var errAuditUnavailable = errors.New("api: the audit row of an impersonated view could not be written")

// whyImpAudit and whyImpUnclassified are the log words of the two ways the audit step fails.
const (
	whyImpAudit        = "impersonated_view_not_audited"
	whyImpUnclassified = "impersonated_route_not_classified"
)

// auditImpersonatedView is the step between the header's acceptance and the handler: for a content route it writes (or finds, within five minutes) the audit row; for metadata it does nothing. It answers the
// failure itself and reports false, in which case the handler must not run.
func (a *API) auditImpersonatedView(w http.ResponseWriter, r *http.Request, adminID, impID, target string) bool {
	class, known := routeViews[r.Pattern]
	if !known {
		a.log.ErrorContext(r.Context(), "impersonated request refused", "reason", whyImpUnclassified, "method", r.Method, "path", r.URL.Path)
		a.fail(w, r, errAuditUnavailable)
		return false
	}
	if class == viewMetadata {
		return true
	}
	_, path, _ := strings.Cut(r.Pattern, " ") // the path pattern, whatever the verb that matched (a HEAD is served by the GET row)
	v := admin.ImpersonatedView{ImpersonationID: impID, Route: path, TargetType: class, TargetID: target, TargetUserID: target}
	if strings.Contains(v.Route, "{id}") {
		id := r.PathValue("id")
		if !isJobID(id) {
			return true // not a job id: the handler answers 404 before it asks any store, and there is nothing to have looked at
		}
		v.TargetID = id
	}
	if err := a.imp.AuditImpersonatedView(r.Context(), adminID, v); err != nil {
		if errors.Is(err, admin.ErrNotAdmin) || errors.Is(err, admin.ErrNoSession) { // the administrator was disabled, or the session revoked, between the check and the row
			a.log.InfoContext(r.Context(), "impersonation refused", "reason", whyImpNotAdmin, "method", r.Method, "path", r.URL.Path)
			a.fail(w, r, errImpersonationInvalid)
			return false
		}
		a.log.ErrorContext(r.Context(), "impersonated request refused", "reason", whyImpAudit, "method", r.Method, "path", r.URL.Path)
		a.fail(w, r, errAuditUnavailable)
		return false
	}
	return true
}
