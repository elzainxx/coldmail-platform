package adminapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/breakglass"
)

// ALERTS (Phase 8, chunk A4; Docs/alerts.md): POST /v1/admin/alerts/test sends an alert of the kind `test` through the same path every real alert takes, so an administrator can prove the webhook works; and the
// break-glass watch's status is shown by two routes that already exist (GET /v1/admin/me and GET /v1/admin/modules/health carry `break_glass`, additive).
//
// THE TEST ALERT IS AN ADMINISTRATOR'S ACT AND IS ON THE RECORD FIRST: the `alert.test` audit row (internal/admin AuditAlertTest) is written in its own committed transaction before anything is handed to the notifier,
// and if it cannot be written nothing is sent (503 `audit_unavailable`). The alert's key is fresh for every call (`test:` and 32 hexadecimal characters; the audit row names it), so the notifier's dedupe can never
// swallow a test. Delivery is ASYNCHRONOUS: the answer says the alert was accepted (`queued`) and how it will be delivered (`delivery`: `webhook`, or `log_only` when no address is configured); the test of
// whether it ARRIVED is the receiver's.

// AlertSender is what the test route asks of the alert engine: *alerts.Webhook satisfies it.
type AlertSender interface {
	alerts.Submitter
}

// AlertAuditor writes the audit row of a test alert: *admin.Store satisfies it.
type AlertAuditor interface {
	AuditAlertTest(ctx context.Context, adminID, reason, key, delivery string) error
}

var (
	_ AlertSender  = (*alerts.Webhook)(nil)
	_ AlertAuditor = (*admin.Store)(nil)
)

// BreakGlassWatch is what the status fields ask of the watcher: *breakglass.Watcher satisfies it.
type BreakGlassWatch interface {
	Status() breakglass.Status
}

var _ BreakGlassWatch = (*breakglass.Watcher)(nil)

// alertsRoutes is the group of routes of: alerts. Its handler is in this file; allRoutes lists the group.
var alertsRoutes = []route{
	{http.MethodPost, "/v1/admin/alerts/test", (*API).alertTest},
}

func alertsMissing(s AlertSender) bool {
	if s == nil {
		return true
	}
	w, ok := s.(*alerts.Webhook)
	return ok && w == nil
}

func (a *API) alertAuditor() AlertAuditor {
	if a.deps.AlertAudit != nil {
		return a.deps.AlertAudit
	}
	return a.store
}

// newTestAlertKey is the fresh key of one test alert: `test:` and 32 lower-case hexadecimal characters (128 random bits).
func newTestAlertKey() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "test:" + hex.EncodeToString(b[:]), nil
}

type alertTestBody struct {
	Reason string `json:"reason"`
}

// alertTest answers POST /v1/admin/alerts/test. The body is optional: none, `{}` or `{"reason": "..."}` (3 to 500 characters when given; blank is the same as none).
func (a *API) alertTest(w http.ResponseWriter, r *http.Request, p principal) {
	if alertsMissing(a.deps.Alerts) {
		a.reply(w, r, codeModuleUnconfig, "module", "alerts")
		return
	}
	var body alertTestBody
	if r.ContentLength != 0 { // a request with no body at all is a request with no reason
		if !a.readJSON(w, r, &body) {
			return
		}
	}
	key, err := newTestAlertKey()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	delivery := a.deps.Alerts.Delivery()
	// the record first: if it cannot be made nothing is sent
	if err := a.alertAuditor().AuditAlertTest(r.Context(), p.AdminID, body.Reason, key, delivery); err != nil {
		a.fail(w, r, err)
		return
	}
	out := a.deps.Alerts.Submit(r.Context(), alerts.Alert{
		Key:      key,
		Kind:     alerts.KindTest,
		Severity: alerts.Warning,
		Summary:  "a test alert sent from the admin console",
		Detail:   map[string]any{"requested_by_id": p.AdminID, "delivery": delivery},
	})
	res := map[string]any{"queued": out == alerts.OutcomeQueued || out == alerts.OutcomeLogged, "delivery": delivery}
	if res["queued"] == false {
		res["reason"] = string(out) // queue_full, closed or (never for a fresh key) deduped
	}
	writeJSON(w, http.StatusOK, res)
}

// breakGlassView is what the console is told of the break-glass watch: `state` is `on`, `off` or `unknown` (unknown is never off), `since` when that state began (null when no probe has answered yet), and, for the
// health page, `last_probe`. A process with no watcher says unknown.
func (a *API) breakGlassView(withProbe bool) map[string]any {
	st := breakglass.Status{State: breakglass.StateUnknown}
	if a.deps.BreakGlassWatch != nil {
		st = a.deps.BreakGlassWatch.Status()
	}
	if st.State != breakglass.StateOn && st.State != breakglass.StateOff {
		st.State = breakglass.StateUnknown
	}
	out := map[string]any{"state": string(st.State), "since": timeOrNil(st.Since)}
	if withProbe {
		out["last_probe"] = timeOrNil(st.LastProbe)
	}
	return out
}

func timeOrNil(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}
