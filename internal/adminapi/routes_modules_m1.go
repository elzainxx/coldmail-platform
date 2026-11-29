package adminapi

import "net/http"

// modulesM1Routes is the group of routes of module 1 (chunk C8, agent G4b; Phase 8, chunk A5): module 1's OPERATOR API, driven through internal/modops (M1Ops), and the legacy read-only node view.
//
//   - nodes: the list and one node, then the five moves of a node ({verb} is drain, undrain, quarantine, unquarantine or reaudit; any other word is a 404) and the node's own warm-up cap;
//   - dials: module 1's live configuration, the edit of a reloadable dial and the removal of an override;
//   - audit: module 1's own record of what its operator API changed, read-only.
//
// Every POST and PUT takes {reason} and is audited FIRST, with module 1's own operation id in the second row (admin.RunM1Call); all of them answer 503 `module_unconfigured` (`details.module` `m1`) while the platform
// holds no operator key for module 1 (PLATFORM_M1_OPERATOR_KEY). The list of nodes ALSO answers the Phase 7 view, with `?source=database` (platform.m1_nodes(): install step 3b), which needs no key. Handlers:
// modules_m1.go (the legacy view), modules_m1_ops.go (nodes), modules_m1_config.go (dials and audit); Docs/admin-api.md has the reference.
var modulesM1Routes = []route{
	{http.MethodGet, "/v1/admin/modules/m1/nodes", (*API).m1NodeList},
	{http.MethodGet, "/v1/admin/modules/m1/nodes/{id}", (*API).m1NodeGet},
	{http.MethodPost, "/v1/admin/modules/m1/nodes/{id}/{verb}", (*API).m1NodeAction},
	{http.MethodPut, "/v1/admin/modules/m1/nodes/{id}/warmup-cap", (*API).m1WarmupCap},
	{http.MethodGet, "/v1/admin/modules/m1/config", (*API).m1ConfigList},
	{http.MethodPut, "/v1/admin/modules/m1/config/{key}", (*API).m1ConfigPut},
	{http.MethodPost, "/v1/admin/modules/m1/config/{key}/clear", (*API).m1ConfigClear},
	{http.MethodGet, "/v1/admin/modules/m1/audit", (*API).m1AuditList},
}
