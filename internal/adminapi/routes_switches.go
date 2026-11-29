package adminapi

import "net/http"

// switchesRoutes is the group of routes of: the panic switch and the per-module kill switches. Its handlers are in switches.go; allRoutes lists the group.
var switchesRoutes = []route{
	{http.MethodGet, "/v1/admin/switches", (*API).getSwitches},
	{http.MethodPost, "/v1/admin/switches/{name}/engage", (*API).engageSwitch},
	{http.MethodPost, "/v1/admin/switches/{name}/release", (*API).releaseSwitch},
}
