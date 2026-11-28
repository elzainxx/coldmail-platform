package adminapi

import "net/http"

// impersonationRoutes is the group of routes of: read-only impersonation (Phase 7, chunk C7; Docs/phase-7-spec.md, decision 12). Its handlers are in impersonation.go; allRoutes lists the group.
//
// The three routes only OPEN, SHOW and END the window. What the window lets a request do is the user API's (internal/api, the header X-Impersonation) and the stores' (every write refused in the store layer).
var impersonationRoutes = []route{
	{http.MethodPost, "/v1/admin/impersonations", (*API).startImpersonation},
	{http.MethodGet, "/v1/admin/impersonations/current", (*API).currentImpersonation},
	{http.MethodPost, "/v1/admin/impersonations/{id}/end", (*API).endImpersonation},
}
