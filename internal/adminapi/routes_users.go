package adminapi

import "net/http"

// usersRoutes is the group of routes of: users, credits, module 3 entitlements and unit costs. Its rows and handlers live in this file (and files named *.go); allRoutes lists the group.
var usersRoutes = []route{
	{http.MethodGet, "/v1/admin/users", (*API).listUsers},
	{http.MethodPost, "/v1/admin/users", (*API).inviteUser},
	{http.MethodGet, "/v1/admin/users/{id}", (*API).getUser},
	{http.MethodPost, "/v1/admin/users/{id}/disable", (*API).disableUser},
	{http.MethodPost, "/v1/admin/users/{id}/enable", (*API).enableUser},
	{http.MethodPost, "/v1/admin/users/{id}/credits/grant", (*API).grantCredits},
	{http.MethodPost, "/v1/admin/users/{id}/credits/adjust", (*API).adjustCredits},
	{http.MethodGet, "/v1/admin/users/{id}/ledger", (*API).userLedger},
	{http.MethodPost, "/v1/admin/users/{id}/m3/enable", (*API).enableM3},
	{http.MethodPost, "/v1/admin/users/{id}/m3/disable", (*API).disableM3},
	{http.MethodGet, "/v1/admin/m3/sync", (*API).m3Sync},
	{http.MethodGet, "/v1/admin/unit-costs", (*API).listUnitCosts},
	{http.MethodPut, "/v1/admin/unit-costs/{unit}", (*API).updateUnitCost},
	{http.MethodGet, "/v1/admin/unit-costs/{unit}/history", (*API).unitCostHistory},
}
