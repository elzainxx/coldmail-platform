package adminapi

import "net/http"

// modulesM1Routes is the group of routes of module 1's read-only view (chunk C8, agent G4b). Module 1 has no operator API: the nodes come from the install function platform.m1_nodes() (modules_m1.go) and the
// dial list is an honest empty answer. Both are GET: there is nothing to act on, so no reason, no audit row and no body. Their handlers live in modules_m1.go; Docs/admin-api.md has the field-by-field reference.
var modulesM1Routes = []route{
	{http.MethodGet, "/v1/admin/modules/m1/nodes", (*API).m1Nodes},
	{http.MethodGet, "/v1/admin/modules/m1/config", (*API).m1Config},
}
