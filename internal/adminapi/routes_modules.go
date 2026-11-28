package adminapi

import "net/http"

// modulesRoutes is the group of routes of module operations (chunk C8): the health of the modules and of the platform's own loops, the stuck jobs, and module 2 and 3's accounts, pools and config
// dials. Module 1's read-only node view is the group of routes_modules_m1.go. Its handlers live in modules_*.go; Docs/admin-api.md has the reference. {module} is m2 or m3 (anything else is a
// 404: module 1 has no operator API). Every POST and PUT takes {reason} and is audited first (admin.RunModuleCall).
var modulesRoutes = []route{
	{http.MethodGet, "/v1/admin/modules/health", (*API).moduleHealth},
	{http.MethodGet, "/v1/admin/ops/stuck-jobs", (*API).stuckJobs},
	{http.MethodGet, "/v1/admin/modules/{module}/accounts", (*API).accountList},
	{http.MethodGet, "/v1/admin/modules/{module}/accounts/{id}", (*API).accountGet},
	{http.MethodGet, "/v1/admin/modules/{module}/accounts/{id}/events", (*API).accountEvents},
	{http.MethodPost, "/v1/admin/modules/{module}/accounts/{id}/{verb}", (*API).accountAction},
	{http.MethodGet, "/v1/admin/modules/m2/pools", (*API).poolList},
	{http.MethodPost, "/v1/admin/modules/m2/pools/{id}/enabled", (*API).poolEnabled},
	{http.MethodGet, "/v1/admin/modules/{module}/config", (*API).configList},
	{http.MethodPut, "/v1/admin/modules/{module}/config/{key}", (*API).configPut},
}
