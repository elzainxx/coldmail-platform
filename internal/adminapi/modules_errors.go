package adminapi

import (
	"errors"

	"github.com/coldmail-platform/platform/internal/modops"
)

func init() { registerMapper(mapModuleError) }

// mapModuleError is the ONE place a module failure becomes an answer (Docs/phase-7-spec.md, decisions 14 and 18). internal/modops has already reduced whatever the module said to one closed word, so
// nothing of the module's text is here to leak; this maps the word:
//
//	unconfigured             503 module_unconfigured  (details.module)
//	not_found                404 not_found
//	conflict                 409 conflict
//	invalid                  400 validation_failed    (details.field and details.why of the first field the module named, both plain identifiers, when it named one)
//	unauthorized, unavailable, timeout, failed
//	                         502 module_failed        (details.module, details.reason)
//
// An `unauthorized` is the module refusing the PLATFORM's operator token (a configuration fault), never the administrator's: the administrator is told which module and the word, nothing more.
func mapModuleError(err error) (Mapped, bool) {
	var me *modops.Error
	if !errors.As(err, &me) {
		return Mapped{}, false
	}
	switch me.Reason {
	case modops.ReasonUnconfigured:
		return Mapped{Code: codeModuleUnconfig, Details: []any{"module", string(me.Module)}}, true
	case modops.ReasonNotFound:
		return Mapped{Code: codeNotFound}, true
	case modops.ReasonConflict:
		return Mapped{Code: codeConflict}, true
	case modops.ReasonInvalid:
		m := Mapped{Code: codeValidationFailed}
		if len(me.Fields) > 0 {
			m.Details = []any{"field", me.Fields[0].Field, "why", me.Fields[0].Why}
		}
		return m, true
	}
	return Mapped{Code: codeModuleFailed, Details: []any{"module", string(me.Module), "reason", string(me.Reason)}}, true
}
