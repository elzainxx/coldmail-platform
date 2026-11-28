package adminapi

import "net/http"

// breakglassRoutes is the group of routes of: the module 3 credential break-glass. Its handler and its error mapper are in breakglass.go; allRoutes lists the group.
var breakglassRoutes = []route{
	{http.MethodPost, "/v1/admin/m3/break-glass", (*API).breakGlass},
}
