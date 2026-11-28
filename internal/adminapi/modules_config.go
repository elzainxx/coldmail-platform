package adminapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modops"
)

// The config dials of module 2 (62) and module 3 (90): read, and edit one at a time through the module's own admin API. Neither module records who changed a dial, so the platform's audit row is the
// only record, and it carries the dial's name, its old value and its new value (a dial whose NAME says it is a credential shows only "[set]" or "[unset]": admin.RedactConfigValue, applied to the
// rows AND to every answer of these routes). A change is read back from the module before the answer says it took effect.

// moduleConfigEntry is a dial as the console receives it. Value and Default are the module's JSON, or "[set]"/"[unset]" when Hidden.
type moduleConfigEntry struct {
	Key         string `json:"key"`
	Value       any    `json:"value"`
	Default     any    `json:"default_value"`
	ValueType   string `json:"value_type"`
	Description string `json:"description"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	// Hidden is true when the dial's name says its value is a credential, so Value and Default are not the module's.
	Hidden bool `json:"hidden"`
}

func configEntryOf(e modops.ConfigEntry) moduleConfigEntry {
	return moduleConfigEntry{
		Key: e.Key, Value: admin.RedactConfigValue(e.Key, e.Value), Default: admin.RedactConfigValue(e.Key, e.Default),
		ValueType: e.ValueType, Description: e.Description, UpdatedAt: e.UpdatedAt, Hidden: admin.SensitiveConfigKey(e.Key),
	}
}

// configList answers GET /v1/admin/modules/{module}/config: every dial of the module, ordered by key. The module does not paginate it, so there is no cursor (`next_cursor` is always empty).
func (a *API) configList(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, _, ok := a.modOps(w, r)
	if !ok {
		return
	}
	entries, err := ops.Config(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]moduleConfigEntry, 0, len(entries))
	for _, e := range entries {
		items = append(items, configEntryOf(e))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": ""})
}

type configPutBody struct {
	// Value is any JSON the dial takes (a scalar, an object or an array); the module validates it. Absent is a validation error; null is a value the module may refuse.
	Value  json.RawMessage `json:"value"`
	Reason string          `json:"reason"`
}

// configPut answers PUT /v1/admin/modules/{module}/config/{key} with {value, reason}.
//
// The dial is read first (an unknown key is a 404 before anything is recorded, and its current value is the audit row's `old`). The module validates the new value; what it refuses comes back as
// `validation_failed` (an ordering rule between two dials as field=<key>, why=ordering). After the module accepts, the dial is read AGAIN and the answer is `module_failed` unless the value read back equals
// the value sent: the audit row's second entry then says verified=false, because the module may now hold the old value, the new or another.
func (a *API) configPut(w http.ResponseWriter, r *http.Request, p principal) {
	ops, mod, ok := a.modOps(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if !modops.ValidKey(key) {
		a.reply(w, r, codeNotFound)
		return
	}
	var req configPutBody
	if !a.readJSON(w, r, &req) {
		return
	}
	if len(req.Value) == 0 {
		a.reply(w, r, codeValidationFailed, "field", "value", "why", "required")
		return
	}
	reason, err := admin.CleanReason(req.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	old, err := ops.GetConfig(r.Context(), key)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	c := admin.ModuleCall{
		Module: mod, Action: admin.ActionModuleConfigUpdate, Subject: key, Reason: reason,
		Details: map[string]any{"module": mod, "key": key, "verb": "set", "old": admin.RedactConfigValue(key, old.Value), "new": admin.RedactConfigValue(key, req.Value)},
	}
	var entry modops.ConfigEntry
	run, err := a.modStore().RunModuleCall(r.Context(), p.AdminID, c, func(ctx context.Context) (admin.ModuleDone, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moduleCallBudget)
		defer cancel()
		var cerr error
		entry, cerr = ops.SetConfig(cctx, key, req.Value)
		if cerr != nil {
			return admin.ModuleDone{Details: unverifiedDetails(cerr)}, cerr
		}
		return admin.ModuleDone{Details: map[string]any{"verified": true}}, nil
	})
	a.noteOutcome(r, run, c)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": configEntryOf(entry)})
}
