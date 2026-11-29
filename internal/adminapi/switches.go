package adminapi

// THE PANIC SWITCH AND THE KILL SWITCHES (Phase 8, chunk B1; Docs/admin-api.md, "Panic switch and kill switches"; internal/switches). Three routes: the state of the four switches with the state of the three modules
// (GET), and engage and release of one switch (POST, a reason of 3 to 500 characters). The handlers are thin: the rules, the reason, the one transaction with the audit row (`switch.engage`, `switch.release`) and
// the refusal of a repeat (409 conflict, `details.reason` `already_engaged` or `not_engaged`) are the store's (internal/admin/switches.go). What a handler adds is what only it can: after the commit it drops the
// process's cached reading of the switches (this process sees its own change at once) and tells the owner (alerts.KindPanicSwitch) through the process's one notifier.
//
// WHAT THE MODULES' STATE IS. `modules` is the truth of the moment, read by the request itself: for each module something concerns (a switch that halts it is engaged, or the platform still holds the prior it
// must put back), its own dial is read through its operator API and compared with what the switches ask; a module nothing concerns is not read at all. The reconcile loop of the leader is what moves the dials; this
// route only looks, so any instance answers it.

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/switches"
)

// SwitchAdmin is what the handlers of this file call. *admin.Store satisfies it; the tests of this package give a fake, so that the HTTP layer is proved without a database and the database half is proved by
// tests/harness against the real store.
type SwitchAdmin interface {
	SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (admin.SwitchChange, error)
	Switches(ctx context.Context, adminID string) (switches.State, error)
}

var _ SwitchAdmin = (*admin.Store)(nil)

// SwitchCache is the process's cached reading of the switches (*switches.Store): it is dropped after a change.
type SwitchCache interface {
	Invalidate()
}

var _ SwitchCache = (*switches.Store)(nil)

func (a *API) sw() SwitchAdmin {
	if a.deps.SwitchAdmin != nil {
		return a.deps.SwitchAdmin
	}
	return a.store
}

type switchBody struct {
	Reason string `json:"reason"`
}

// switchView is one switch as the console is told it. `reason` and `changed_by_name` are null for a switch nobody has touched.
func switchView(sw switches.Switch) map[string]any {
	return map[string]any{
		"name": sw.Name, "engaged": sw.Engaged, "reason": nullIfEmpty(sw.Reason), "changed_by_name": nullIfEmpty(sw.ChangedByName), "changed_at": sw.ChangedAt.UTC().Format(time.RFC3339),
	}
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func moduleView(v switches.ModuleView) map[string]any {
	out := map[string]any{"module": v.Module, "halted": v.Halted, "configured": v.Configured, "desired": nil, "observed": nil, "converged": v.Converged, "since": nil}
	if v.Desired != nil {
		out["desired"] = *v.Desired
	}
	if v.Observed != nil {
		out["observed"] = *v.Observed
	}
	if v.Since != nil {
		out["since"] = v.Since.UTC().Format(time.RFC3339)
	}
	return out
}

// GET /v1/admin/switches
func (a *API) getSwitches(w http.ResponseWriter, r *http.Request, p principal) {
	st, err := a.sw().Switches(r.Context(), p.AdminID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	list := make([]map[string]any, 0, len(st.Switches))
	for _, sw := range st.Switches {
		list = append(list, switchView(sw))
	}
	views := switches.Observer{Dials: a.deps.SwitchDials}.Views(r.Context(), st)
	mods := make([]map[string]any, 0, len(views))
	for _, v := range views {
		mods = append(mods, moduleView(v))
	}
	writeJSON(w, http.StatusOK, map[string]any{"switches": list, "modules": mods})
}

// POST /v1/admin/switches/{name}/engage {reason}
func (a *API) engageSwitch(w http.ResponseWriter, r *http.Request, p principal) {
	a.setSwitch(w, r, p, true)
}

// POST /v1/admin/switches/{name}/release {reason}
func (a *API) releaseSwitch(w http.ResponseWriter, r *http.Request, p principal) {
	a.setSwitch(w, r, p, false)
}

func (a *API) setSwitch(w http.ResponseWriter, r *http.Request, p principal, engaged bool) {
	name := r.PathValue("name")
	if !switches.ValidName(name) {
		a.reply(w, r, codeNotFound) // an unknown switch is a 404 whatever the body says (and before it is read)
		return
	}
	var body switchBody
	if !a.readJSON(w, r, &body) {
		return
	}
	ch, err := a.sw().SetSwitch(r.Context(), p.AdminID, name, engaged, body.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// the transaction has committed: this process sees the change at once, and the owner is told (an alert is a report and never fails the request)
	if a.deps.SwitchCache != nil {
		a.deps.SwitchCache.Invalidate()
	}
	a.alertSwitch(r.Context(), p.AdminID, ch)
	writeJSON(w, http.StatusOK, map[string]any{"switch": switchView(switches.Switch{
		Name: ch.Name, Engaged: ch.Engaged, Reason: ch.Reason, ChangedBy: ch.ChangedBy, ChangedByName: ch.ChangedByName, ChangedAt: ch.ChangedAt,
	})})
}

// alertSwitch tells the owner that a switch was thrown or released. Severity is critical only for the panic being engaged. The key holds the change's own time, so every change is its own alert and the dedupe
// window never swallows a second throw of the same switch. The detail holds the switch, whether it is engaged and the administrator's id; the reason is in the audit log, not in the alert.
func (a *API) alertSwitch(ctx context.Context, adminID string, ch admin.SwitchChange) {
	if alertsMissing(a.deps.Alerts) {
		return
	}
	word, sev, summary := "release", alerts.Warning, "the switch "+ch.Name+" was released: new work is allowed again"
	if ch.Engaged {
		word, sev, summary = "engage", alerts.Warning, "the kill switch "+ch.Name+" was engaged: new work of that module is halted"
		if ch.Name == switches.Panic {
			sev, summary = alerts.Critical, "the panic switch was engaged: new work is halted in every module"
		}
	}
	a.deps.Alerts.Notify(context.WithoutCancel(ctx), alerts.Alert{
		Key:      alerts.KindPanicSwitch + ":" + ch.Name + ":" + word + ":" + strconv.FormatInt(ch.ChangedAt.UnixNano(), 10),
		Kind:     alerts.KindPanicSwitch,
		Severity: sev,
		Summary:  summary,
		Detail:   map[string]any{"switch": ch.Name, "engaged": ch.Engaged, "changed_by_id": adminID},
	})
}
