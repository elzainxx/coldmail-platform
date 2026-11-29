package adminapi

// modules_m1_config.go: module 1's live configuration and its own audit in the console (Phase 8, chunk A5; the nodes are modules_m1_ops.go). Module 1 lists EVERY dial it reads and says, for each, whether it can be
// changed without a restart (`reloadable`) and why not (`restart_reason`); the console offers an edit only for a reloadable dial. An edit sends the value to module 1, which parses it with the parser its own
// environment read uses and judges the whole configuration as a boot would; the dial is then READ AGAIN and the answer is `502 module_error` (`details.reason` `unverified`) unless the value in force is the value
// that was sent. A dial is `clear`ed, not edited back to a value: removing the override returns it to the environment's, and the read back must say so.
//
// WHAT A RESPONSE MAY SHOW OF A DIAL. Module 1 returns no value for a secret and says `secret` true; this file also hides every dial whose NAME says it holds a credential or an address with one
// (admin.SensitiveConfigKey, the rule of modules 2 and 3), so a dial that module 1 forgot to mark cannot be shown. A hidden dial shows "[set]" or "[unset]" (from `env_set`) in value, default_value and env_value.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modops"
)

// m1ConfigEntry is a dial as the console receives it: module 1's entry with the value rules above applied. Hidden is true when value, default_value and env_value are not module 1's.
type m1ConfigEntry struct {
	Key           string  `json:"key"`
	Env           string  `json:"env"`
	Value         any     `json:"value"`
	DefaultValue  any     `json:"default_value"`
	EnvValue      any     `json:"env_value"`
	EnvSet        bool    `json:"env_set"`
	ValueType     string  `json:"value_type"`
	Source        string  `json:"source"`
	Reloadable    bool    `json:"reloadable"`
	RestartReason *string `json:"restart_reason"`
	Secret        bool    `json:"secret"`
	Description   string  `json:"description"`
	Constraint    string  `json:"constraint"`
	// Allowed lists the accepted words of an enumerated dial (`serving`, `accept_and_defer`, `reject`); empty for every other dial.
	Allowed   []string           `json:"allowed"`
	Override  *modops.M1Override `json:"override"`
	UpdatedAt *string            `json:"updated_at"`
	Hidden    bool               `json:"hidden"`
}

func m1ConfigEntryOf(e modops.M1ConfigEntry) m1ConfigEntry {
	v := m1ConfigEntry{
		Key: e.Key, Env: e.Env, EnvSet: e.EnvSet, ValueType: e.ValueType, Source: e.Source, Reloadable: e.Reloadable, RestartReason: e.RestartReason, Secret: e.Secret,
		Description: e.Description, Constraint: e.Constraint, Allowed: e.Allowed, Override: e.Override, UpdatedAt: e.UpdatedAt,
	}
	switch {
	case e.Secret:
		state := "[unset]"
		if e.EnvSet {
			state = "[set]"
		}
		v.Value, v.DefaultValue, v.EnvValue, v.Hidden = state, state, state, true
	case admin.SensitiveConfigKey(e.Key):
		v.Value, v.DefaultValue, v.EnvValue = admin.RedactConfigValue(e.Key, e.Value), admin.RedactConfigValue(e.Key, e.DefaultValue), admin.RedactConfigValue(e.Key, e.EnvValue)
		v.Hidden = true
	default:
		v.Value, v.DefaultValue, v.EnvValue = json.RawMessage(e.Value), json.RawMessage(e.DefaultValue), json.RawMessage(e.EnvValue)
	}
	// an override's reason is the administrator's own text (typed through this console), shown as module 1 holds it; a hidden dial has no override (it cannot be changed), and none is shown if one appears
	if v.Hidden {
		v.Override = nil
	}
	return v
}

// m1ConfigList answers GET /v1/admin/modules/m1/config: every dial module 1 reads, ordered by key as it orders them, `{"items":[dial],"next_cursor":""}` (not paged). `reloadable` false dials carry their
// `restart_reason`; the console edits only the reloadable ones.
func (a *API) m1ConfigList(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	entries, err := ops.Config(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]m1ConfigEntry, 0, len(entries))
	for _, e := range entries {
		items = append(items, m1ConfigEntryOf(e))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": ""})
}

type m1ConfigPutBody struct {
	// Value is a number, a string or a boolean (module 1's dials take nothing else): absent is a validation error, null is `clear`'s job.
	Value  json.RawMessage `json:"value"`
	Reason string          `json:"reason"`
}

// isScalar reports whether raw is a JSON number, string or boolean.
func isScalar(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	if s == "" || !json.Valid(raw) {
		return false
	}
	switch s[0] {
	case '{', '[':
		return false
	}
	return s != "null"
}

// m1ConfigPut answers PUT /v1/admin/modules/m1/config/{key} with {value, reason}: `{"config":dial,"operation":operation}`, the dial read back from module 1 before the answer says it took effect (live: module 1
// installs the new value before it answers, no restart). A dial that needs a restart is `422 restart_required` (and nothing was changed); a value module 1 refuses, alone or against another dial, is `400
// invalid_value` (details.field `value`, or the dial's own key with why `ordering`); an unknown dial is `404 not_found`; a value equal to the one in force is a success whose operation says `unchanged`. Audited as
// module.m1.config.update, the first row before module 1 is called.
func (a *API) m1ConfigPut(w http.ResponseWriter, r *http.Request, p principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if !modops.ValidKey(key) {
		a.reply(w, r, codeNotFound)
		return
	}
	var req m1ConfigPutBody
	if !a.readJSON(w, r, &req) {
		return
	}
	switch {
	case len(req.Value) == 0:
		a.reply(w, r, codeInvalidValue, "field", "value", "why", "required")
		return
	case !isScalar(req.Value):
		a.reply(w, r, codeInvalidValue, "field", "value", "why", "malformed")
		return
	}
	reason, who, ok := a.m1identity(w, r, p, req.Reason)
	if !ok {
		return
	}
	c := admin.M1Call{Action: admin.ActionM1ConfigUpdate, Subject: key, Reason: reason,
		Details: map[string]any{"module": "m1", "key": key, "verb": "set", "new": admin.RedactConfigValue(key, req.Value)}}
	var res modops.M1ConfigResult
	if !a.runM1(w, r, p, c, func(ctx context.Context, idem string) (admin.M1Done, error) {
		var cerr error
		res, cerr = ops.SetConfig(ctx, key, req.Value, who, reason, idem)
		if cerr != nil {
			return admin.M1Done{Details: m1FailureDetails(cerr)}, cerr
		}
		done := admin.M1Done{Details: m1OperationDetails(res.Operation, key)}
		if res.Operation.Outcome == modops.M1OutcomeUnchanged {
			done.Outcome = admin.OutcomeUnchanged
		}
		return done, nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": m1ConfigEntryOf(res.Config), "operation": res.Operation})
}

// m1ConfigClear answers POST /v1/admin/modules/m1/config/{key}/clear with {reason}: `{"config":dial,"operation":operation}`, the dial read back from module 1 and required to say `env` and no override. A dial that
// has no override is `409 already_in_state` (the outcome row says `unchanged`). Audited as module.m1.config.clear.
func (a *API) m1ConfigClear(w http.ResponseWriter, r *http.Request, p principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if !modops.ValidKey(key) {
		a.reply(w, r, codeNotFound)
		return
	}
	var req moduleReasonBody
	if !a.readJSON(w, r, &req) {
		return
	}
	reason, who, ok := a.m1identity(w, r, p, req.Reason)
	if !ok {
		return
	}
	c := admin.M1Call{Action: admin.ActionM1ConfigClear, Subject: key, Reason: reason, Details: map[string]any{"module": "m1", "key": key, "verb": "clear"}}
	var res modops.M1ConfigResult
	if !a.runM1(w, r, p, c, func(ctx context.Context, idem string) (admin.M1Done, error) {
		var cerr error
		res, cerr = ops.ClearConfig(ctx, key, who, reason, idem)
		if cerr != nil {
			return admin.M1Done{Details: m1FailureDetails(cerr)}, cerr
		}
		return admin.M1Done{Details: m1OperationDetails(res.Operation, key)}, nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": m1ConfigEntryOf(res.Config), "operation": res.Operation})
}

// m1AuditList answers GET /v1/admin/modules/m1/audit?action=&target=&cursor=&limit=: module 1's OWN record of what its operator API changed, newest first, `{"items":[entry],"next_cursor"}`. A read of module
// 1's audit, passed through field by field (no body of a request, no secret: module 1's rows hold only the governed state); it writes no row of the platform's. `action` is one of module 1's nine
// (`node.drain`, ..., `config.clear`), `target` a node id or a dial key; the platform's own record of the same operations is `GET /v1/admin/audit`, the rows of the actions module.m1.* (they carry module 1's
// `operation_id`, which is the `id` of the entry here).
func (a *API) m1AuditList(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	page, err := ops.Audit(r.Context(), q.Get("action"), q.Get("target"), cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
